package main

import (
	"encoding/binary"
	"fmt"
	"math"
	"math/rand"
	"net"
	"strings"
	"sync"
	"time"
)

// Sim is a pretend WING with a pretend band, for practising away from the
// desk and for the automated tests. It speaks the same two protocols.
type Sim struct {
	mu      sync.Mutex
	p       map[string]any // float64, int or string
	level   [numCh + 1]float64
	Locked  bool // like Remote Lock: accept writes, change nothing
	osc     *net.UDPConn
	nat     net.Listener
	mtrTo   *net.UDPAddr
	Steady  bool // no random variation, for tests
	started time.Time
	stop    chan struct{}
}

var simBand = []struct {
	n     int
	name  string
	level float64
	fdr   float64
}{{1, "Kick", -20, -5}, {2, "Snare", -22, -8}, {3, "Bass", -18, -6}, {4, "Elec Gtr", -21, -9},
	{5, "Acoustic Gtr", -20, -8}, {6, "Keys", -22, -9}, {9, "Lead Vox", -19, -2}, {10, "BGV 1", -24, -7}, {11, "Pastor", silence, -3}}

func startSim() (*Sim, error) {
	s := &Sim{p: map[string]any{}, started: time.Now(), stop: make(chan struct{})}
	for i := range s.level {
		s.level[i] = silence
	}
	for n := 1; n <= numCh; n++ {
		for k, v := range map[string]any{"name": "", "fdr": -144.0, "mute": 0, "tags": "", "gate/on": 0,
			"in/set/srcauto": 0, "in/set/altsrc": 0, "in/set/trim": 0.0, "in/conn/grp": "A", "in/conn/in": n,
			"in/conn/altgrp": "USB", "in/conn/altin": n, "main/1/on": 1, "main/1/lvl": 0.0,
			"eq/on": 1, "eq/mdl": "STD"} {
			s.p[chAddr(n, k)] = v
		}
		for b := 1; b <= 4; b++ {
			s.p[chAddr(n, fmt.Sprintf("eq/%dg", b))] = 0.0
			s.p[chAddr(n, fmt.Sprintf("eq/%df", b))] = 200 * math.Pow(3, float64(b-1))
			s.p[chAddr(n, fmt.Sprintf("eq/%dq", b))] = 1.0
		}
		for b := 1; b <= 16; b++ {
			s.p[chAddr(n, fmt.Sprintf("send/%d/on", b))] = 1
			m := "PRE"
			if b > 12 {
				m = "POST"
			}
			s.p[chAddr(n, fmt.Sprintf("send/%d/mode", b))] = m
		}
		for _, g := range []string{"A", "LCL", "AUX"} {
			a := fmt.Sprintf("/io/in/%s/%d/", g, n)
			s.p[a+"g"], s.p[a+"vph"], s.p[a+"mute"] = 20.0, 0, 0
		}
	}
	for d := 1; d <= 16; d++ {
		s.p[fmt.Sprintf("/dca/%d/mute", d)], s.p[fmt.Sprintf("/dca/%d/fdr", d)] = 0, 0.0
		s.p[fmt.Sprintf("/mgrp/%d/mute", d)] = 0
	}
	s.p["/io/altsw"], s.p["/main/1/mute"], s.p["/main/1/fdr"] = 0, 0, 0.0
	for _, b := range simBand {
		s.p[chAddr(b.n, "name")], s.p[chAddr(b.n, "fdr")], s.level[b.n] = b.name, b.fdr, b.level
	}
	s.p[chAddr(5, "in/set/altsrc")] = 1 // the classic fault, ready to practise on

	lo := net.IPv4(127, 0, 0, 1)
	var err error
	if s.osc, err = net.ListenUDP("udp4", &net.UDPAddr{IP: lo}); err != nil {
		return nil, err
	}
	if s.nat, err = net.Listen("tcp4", "127.0.0.1:0"); err != nil {
		return nil, err
	}
	go s.serveOSC()
	go s.serveNative()
	go s.sendMeters()
	return s, nil
}

func (s *Sim) Ports() (int, int) {
	return s.osc.LocalAddr().(*net.UDPAddr).Port, s.nat.Addr().(*net.TCPAddr).Port
}

func (s *Sim) Close() { close(s.stop); s.osc.Close(); s.nat.Close() }

func (s *Sim) Put(a string, v any)     { s.mu.Lock(); s.p[a] = v; s.mu.Unlock() }
func (s *Sim) Level(n int, db float64) { s.mu.Lock(); s.level[n] = db; s.mu.Unlock() }
func (s *Sim) Read(a string) any       { s.mu.Lock(); defer s.mu.Unlock(); return s.p[a] }

func (s *Sim) serveOSC() {
	buf := make([]byte, 65536)
	for {
		n, from, err := s.osc.ReadFromUDP(buf)
		if err != nil {
			return
		}
		addr, args, err := oscDecode(buf[:n])
		if err != nil {
			continue
		}
		s.mu.Lock()
		cur, known := s.p[addr]
		if known && len(args) == 1 && !s.Locked {
			switch cur.(type) {
			case float64:
				if f, ok := args[0].(float64); ok {
					s.p[addr] = math.Round(f*10) / 10
				}
			case int:
				if i, ok := args[0].(int); ok {
					s.p[addr] = i
				}
			case string:
				if x, ok := args[0].(string); ok {
					s.p[addr] = x
				}
			}
		}
		s.mu.Unlock()
		if !known || len(args) > 0 {
			continue
		}
		var out []byte
		switch x := cur.(type) { // same reply shapes as the console
		case float64:
			out = oscEncode(addr, fmt.Sprintf("%.1f", x), 0.5, x)
		case int:
			out = oscEncode(addr, fmt.Sprint(x), float64(x), x)
		case string:
			out = oscEncode(addr, x)
		}
		s.osc.WriteToUDP(out, from)
	}
}

func (s *Sim) serveNative() {
	for {
		c, err := s.nat.Accept()
		if err != nil {
			return
		}
		go func() {
			defer c.Close()
			b := make([]byte, 4096)
			for {
				n, err := c.Read(b)
				if err != nil {
					return
				}
				if i := strings.Index(string(b[:n]), "\xDF\xD3\xD3"); i >= 0 && i+5 <= n {
					ip := c.RemoteAddr().(*net.TCPAddr).IP
					s.mu.Lock()
					s.mtrTo = &net.UDPAddr{IP: ip, Port: int(b[i+3])<<8 | int(b[i+4])}
					s.mu.Unlock()
				}
			}
		}()
	}
}

func (s *Sim) sendMeters() {
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		return
	}
	defer c.Close()
	t := time.NewTicker(20 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-s.stop:
			return
		case <-t.C:
		}
		s.mu.Lock()
		el := time.Since(s.started).Seconds()
		b := binary.BigEndian.AppendUint32(nil, meterReport)
		for n := 1; n <= numCh; n++ {
			l := s.level[n]
			if s.p[chAddr(n, "in/set/altsrc")] == 1 || s.p[chAddr(n, "in/conn/grp")] == "OFF" {
				l = silence
			}
			if l > -100 && !s.Steady { // a singer who drifts louder and softer
				l += 4*math.Sin(el/5+float64(n)) + 2*rand.Float64()
			}
			f := s.p[chAddr(n, "fdr")].(float64)
			out := max(silence, l+f)
			for _, v := range []float64{l, l, out, out, silence, 0, silence, 0} {
				b = binary.BigEndian.AppendUint16(b, uint16(int16(v*256)))
			}
		}
		to := s.mtrTo
		s.mu.Unlock()
		if to != nil {
			c.WriteToUDP(b, to)
		}
	}
}
