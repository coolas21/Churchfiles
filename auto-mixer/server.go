package main

import (
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

//go:embed web
var webFiles embed.FS

type chView struct {
	N      int     `json:"n"`
	Name   string  `json:"name"`
	Role   string  `json:"role"`
	Ride   bool    `json:"ride"`
	In     float64 `json:"in"`
	Fdr    float64 `json:"fdr"`
	Offset float64 `json:"offset"`
	Muted  bool    `json:"muted"`
	Active bool    `json:"active"`
	Why    string  `json:"why"`
	Paused bool    `json:"paused"`
	HasRef bool    `json:"hasRef"`
	Undo   bool    `json:"undo"`
}

func (e *Engine) view() map[string]any {
	e.mu.Lock()
	defer e.mu.Unlock()
	now := time.Now()
	chs := []chView{}
	for n := 1; n <= numCh; n++ {
		c, s := &e.ch[n], e.conf(n)
		chs = append(chs, chView{n, c.name, s.Role, s.Ride, c.in, c.fdr, c.offset, c.muted, e.active(n) && c.in > -100,
			e.blocked(n), now.Before(c.pauseUntil), s.HasRef, len(e.eqUndo[n]) > 0})
	}
	learn := 0
	if e.learning {
		learn = int(e.learnEnd.Sub(now).Seconds()) + 1
	}
	good := ""
	if e.set.KnownGood != nil {
		good = e.set.KnownGood.Taken.Format("Jan 2, 3:04 PM")
	}
	s := e.set
	s.Channels, s.KnownGood = nil, nil
	s.EarBuses = append([]int{}, s.EarBuses...)
	return map[string]any{"connected": e.wing != nil && e.wing.Alive(), "meters": now.Sub(e.lastMeter) < time.Second,
		"live": e.live, "learning": learn, "duck": e.duck, "frozen": now.Before(e.freezeTil), "note": e.note,
		"log": append([]string{}, e.log...), "channels": chs, "settings": s, "knownGood": good, "practice": e.sim, "roles": roles}
}

// guard keeps other web pages the Mac has open from controlling the console.
func guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h, _, err := net.SplitHostPort(r.Host)
		if err != nil {
			h = r.Host
		}
		if h != "127.0.0.1" && h != "localhost" {
			http.Error(w, "not allowed", http.StatusForbidden)
			return
		}
		if r.Method != http.MethodGet && (r.Header.Get("X-Automixer") != "1" ||
			(r.Header.Get("Origin") != "" && r.Header.Get("Origin") != "http://"+r.Host)) {
			http.Error(w, "not allowed", http.StatusForbidden)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

func post[T any](mux *http.ServeMux, path string, fn func(T) (any, error)) {
	mux.HandleFunc("POST "+path, func(w http.ResponseWriter, r *http.Request) {
		var in T
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&in); err != nil {
			http.Error(w, `{"error":"bad request"}`, http.StatusBadRequest)
			return
		}
		out, err := fn(in)
		if err != nil {
			out = map[string]string{"error": err.Error()}
		} else if out == nil {
			out = map[string]bool{"ok": true}
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(out)
	})
}

func validCh(n int) error {
	if n < 1 || n > numCh {
		return fmt.Errorf("pick a channel from 1 to %d", numCh)
	}
	return nil
}

func (e *Engine) handler(realStore Store, startPractice func() error, quit func()) http.Handler {
	mux := http.NewServeMux()
	web, _ := fs.Sub(webFiles, "web")
	mux.Handle("GET /", http.FileServerFS(web))
	mux.HandleFunc("GET /api/hello", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "wing-auto-mixer") })
	mux.HandleFunc("GET /api/state", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(e.view())
	})
	type none struct{}
	type chReq struct {
		Ch int `json:"ch"`
	}
	post(mux, "/api/find", func(none) (any, error) { return discover(), nil })
	post(mux, "/api/connect", func(in struct {
		IP string `json:"ip"`
	}) (any, error) {
		ip := net.ParseIP(strings.TrimSpace(in.IP))
		if ip == nil || ip.To4() == nil {
			return nil, fmt.Errorf("type the WING's address, such as 192.168.1.50")
		}
		e.useStore(realStore, false)
		return nil, e.Connect(ip.String(), 2223, 2222)
	})
	post(mux, "/api/practice", func(none) (any, error) { return nil, startPractice() })
	post(mux, "/api/live", func(in struct {
		On      bool `json:"on"`
		Restore bool `json:"restore"`
	}) (any, error) {
		return nil, e.SetLive(in.On, in.Restore)
	})
	post(mux, "/api/learn", func(in struct {
		Seconds int `json:"seconds"`
	}) (any, error) {
		return nil, e.StartLearn(in.Seconds)
	})
	post(mux, "/api/channel", func(in struct {
		Ch   int    `json:"ch"`
		Role string `json:"role"`
		Ride bool   `json:"ride"`
	}) (any, error) {
		if err := validCh(in.Ch); err != nil {
			return nil, err
		}
		if !slices.Contains(roles, in.Role) {
			return nil, fmt.Errorf("unknown role")
		}
		e.mu.Lock()
		c := e.conf(in.Ch)
		c.Role, c.Ride = in.Role, in.Ride
		e.set.Channels[in.Ch] = c
		e.mu.Unlock()
		e.save()
		return nil, nil
	})
	post(mux, "/api/settings", func(in map[string]any) (any, error) {
		e.mu.Lock()
		s := e.set
		s.EarBuses = nil // decode into a fresh slice, never over the old one
		delete(in, "channels")
		delete(in, "knownGood")
		b, _ := json.Marshal(in)
		if err := json.Unmarshal(b, &s); err != nil {
			e.mu.Unlock()
			return nil, fmt.Errorf("bad setting")
		}
		if _, ok := in["earBuses"]; !ok {
			s.EarBuses = e.set.EarBuses
		}
		s.WingIP = e.set.WingIP
		s.sane()
		e.set = s
		if e.wing != nil {
			e.findEarSends(e.wing)
		}
		e.mu.Unlock()
		e.save()
		return nil, nil
	})
	post(mux, "/api/refresh", func(none) (any, error) {
		e.mu.Lock()
		w := e.wing
		e.mu.Unlock()
		if w == nil {
			return nil, fmt.Errorf("connect to the WING first")
		}
		e.refresh(w)
		return nil, nil
	})
	post(mux, "/api/knowngood", func(none) (any, error) { _, err := e.SaveKnownGood(); return nil, err })
	post(mux, "/api/ask", func(in struct {
		Text string `json:"text"`
	}) (any, error) {
		names := map[int]string{}
		e.mu.Lock()
		for n := 1; n <= numCh; n++ {
			names[n] = e.ch[n].name
		}
		e.mu.Unlock()
		return parse(in.Text, names), nil
	})
	var docMu sync.Mutex // one look or fix at a time
	post(mux, "/api/doctor", func(in struct {
		Ch    int  `json:"ch"`
		Start bool `json:"start"`
	}) (any, error) {
		if err := validCh(in.Ch); err != nil {
			return nil, err
		}
		docMu.Lock()
		defer docMu.Unlock()
		if in.Start {
			e.DoctorStart(in.Ch)
		}
		e.mu.Lock()
		auto := e.set.AutoFix
		e.mu.Unlock()
		return e.Doctor(in.Ch, auto)
	})
	post(mux, "/api/fix", func(in struct {
		Ch int    `json:"ch"`
		ID string `json:"id"`
	}) (any, error) {
		if err := validCh(in.Ch); err != nil {
			return nil, err
		}
		docMu.Lock()
		defer docMu.Unlock()
		return nil, e.ApplyFix(in.Ch, in.ID)
	})
	post(mux, "/api/eq/plan", func(in struct {
		Ch    int      `json:"ch"`
		Tone  []string `json:"tone"`
		Bands []Band   `json:"bands"`
	}) (any, error) {
		if err := validCh(in.Ch); err != nil {
			return nil, err
		}
		return e.PlanEQ(in.Ch, in.Tone, in.Bands)
	})
	var eqMu sync.Mutex
	post(mux, "/api/eq/apply", func(in EQPlan) (any, error) {
		if err := validCh(in.Ch); err != nil {
			return nil, err
		}
		eqMu.Lock()
		defer eqMu.Unlock()
		return nil, e.ApplyEQ(in.Ch, in.Filters)
	})
	post(mux, "/api/eq/undo", func(in chReq) (any, error) {
		if err := validCh(in.Ch); err != nil {
			return nil, err
		}
		eqMu.Lock()
		defer eqMu.Unlock()
		return nil, e.UndoEQ(in.Ch)
	})
	post(mux, "/api/speakers", func(in struct {
		Bands []Band  `json:"bands"`
		Low   float64 `json:"low"`
	}) (any, error) {
		f := fit(in.Bands, roomShape, clamp(in.Low, 40, 200), 14000, 8, 3, 0.8, 6)
		if f == nil {
			f = []Filter{}
		}
		return map[string]any{"filters": f}, nil
	})
	post(mux, "/api/ringing", func(in struct {
		Hz float64 `json:"hz"`
	}) (any, error) {
		e.Freeze(in.Hz)
		return nil, nil
	})
	post(mux, "/api/venu", func(in struct{ IP, Password string }) (any, error) {
		ip := net.ParseIP(strings.TrimSpace(in.IP))
		if ip == nil {
			return nil, fmt.Errorf("type the VENU360's address first")
		}
		ok, rep := venuCheck(ip.String(), "19272", in.Password)
		return map[string]any{"ok": ok, "report": rep}, nil
	})
	post(mux, "/api/quit", func(none) (any, error) {
		e.SetLive(false, false)
		time.AfterFunc(300*time.Millisecond, quit)
		return nil, nil
	})
	return guard(mux)
}
