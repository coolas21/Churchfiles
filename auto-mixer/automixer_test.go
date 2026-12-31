package main

import (
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func rig(t *testing.T) (*Engine, *Sim) {
	t.Helper()
	s, err := startSim()
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.Steady = true
	s.mu.Unlock()
	e := newEngine(Store{t.TempDir()})
	e.set.MetersOK, e.set.EarsChosen, e.set.EarBuses = true, true, []int{1, 2}
	e.sim = true
	o, n := s.Ports()
	if err := e.Connect("127.0.0.1", o, n); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.wing.Close(); time.Sleep(20 * time.Millisecond); s.Close() })
	eventually(t, 3*time.Second, "meters", func() bool { return e.ch[1].in > -30 && e.ch[1].fdrKnown }, e)
	return e, s
}

func eventually(t *testing.T, d time.Duration, what string, f func() bool, e *Engine) {
	t.Helper()
	for end := time.Now().Add(d); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		e.mu.Lock()
		ok := f()
		e.mu.Unlock()
		if ok {
			return
		}
	}
	t.Fatalf("timed out waiting for: %s", what)
}

// teach sets references directly to the sim's steady levels.
func teach(e *Engine) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, b := range simBand {
		if b.level > -100 {
			e.conf(b.n).Ref, e.conf(b.n).HasRef = b.level, true
		}
	}
	if v, b, ok := e.balance(false); ok {
		e.set.Margin, e.set.MarginKnown = v-b, true
	}
}

func fdr(s *Sim, n int) float64 { return s.Read(chAddr(n, "fdr")).(float64) }

func TestRidesVocalWithinLimitsAndRestores(t *testing.T) {
	t.Parallel()
	e, s := rig(t)
	teach(e)
	if e.conf(9).Role != "lead" || e.conf(11).Role != "speech" || e.conf(4).Role != "guitar" {
		t.Fatal("roles were not guessed from names")
	}
	if err := e.SetLive(true, false); err != nil {
		t.Fatal(err)
	}
	time.Sleep(700 * time.Millisecond)
	if d := math.Abs(fdr(s, 9) + 2); d > 0.2 {
		t.Fatalf("a singer at their normal level was moved by %.1f dB", d)
	}
	s.Level(9, -31) // sings 12 dB quieter: wants more than the 3 dB allowed
	eventually(t, 5*time.Second, "vocal boosted to its limit", func() bool { return fdr(s, 9) > 0.8 }, e)
	time.Sleep(time.Second)
	if f := fdr(s, 9); f > 1.05 {
		t.Fatalf("vocal went past its limit: %.1f", f)
	}
	eventually(t, 5*time.Second, "band ducked", func() bool { return fdr(s, 4) < -11 }, e)
	if f := fdr(s, 4); f < -14.1 {
		t.Fatalf("guitar moved too far: %.1f", f)
	}
	s.Level(9, -9) // now shouting
	eventually(t, 5*time.Second, "vocal lowered", func() bool { return fdr(s, 9) < -6 }, e)
	if f := fdr(s, 9); f < -8.05 {
		t.Fatalf("vocal went below its limit: %.1f", f)
	}
	e.SetLive(false, true)
	time.Sleep(200 * time.Millisecond)
	if fdr(s, 9) != -2 || fdr(s, 4) != -9 {
		t.Fatalf("faders were not put back: %.1f %.1f", fdr(s, 9), fdr(s, 4))
	}
}

func TestWatchModeWritesNothing(t *testing.T) {
	t.Parallel()
	e, s := rig(t)
	teach(e)
	s.Level(9, -30)
	eventually(t, 4*time.Second, "a suggested ride", func() bool { return e.ch[9].offset > 1 }, e)
	if fdr(s, 9) != -2 {
		t.Fatal("watch mode moved a fader")
	}
}

func TestSilenceIsNotBoosted(t *testing.T) {
	t.Parallel()
	e, s := rig(t)
	teach(e)
	e.SetLive(true, false)
	s.Level(9, -45) // only bleed: 26 dB under the singer's level
	time.Sleep(3500 * time.Millisecond)
	if f := fdr(s, 9); f > -1.8 {
		t.Fatalf("an unused mic was raised to %.1f", f)
	}
}

func TestOperatorAlwaysWins(t *testing.T) {
	t.Parallel()
	e, s := rig(t)
	teach(e)
	e.SetLive(true, false)
	s.Level(9, -31)
	eventually(t, 5*time.Second, "ride", func() bool { return fdr(s, 9) > 0 }, e)
	s.Put(chAddr(9, "fdr"), -12.0)
	eventually(t, 2*time.Second, "hand-off", func() bool { return e.ch[9].anchor == -12 }, e)
	time.Sleep(1500 * time.Millisecond)
	if f := fdr(s, 9); f != -12 {
		t.Fatalf("the app fought the operator: %.1f", f)
	}
}

func TestEarFeedsMutedAndUnsafeStarts(t *testing.T) {
	t.Parallel()
	e, s := rig(t)
	teach(e)
	s.Put(chAddr(9, "send/2/mode"), "POST")
	e.refresh(e.wing)
	s.Put(chAddr(4, "mute"), 1)
	eventually(t, 2*time.Second, "mute seen", func() bool { return e.ch[4].muted }, e)
	e.mu.Lock()
	why := e.blocked(9)
	e.set.MetersOK = false
	e.mu.Unlock()
	if !strings.Contains(why, "in-ear") {
		t.Fatalf("a channel feeding ears would be ridden: %q", why)
	}
	if e.SetLive(true, false) == nil {
		t.Fatal("started without the meter check")
	}
	e.mu.Lock()
	e.set.MetersOK = true
	e.mu.Unlock()
	e.SetLive(true, false)
	s.Level(9, -31)
	s.Level(4, -40)
	time.Sleep(1500 * time.Millisecond)
	if fdr(s, 9) != -2 || fdr(s, 4) != -9 {
		t.Fatal("moved a blocked channel")
	}
}

func TestFreezeStopsBoosts(t *testing.T) {
	t.Parallel()
	e, s := rig(t)
	teach(e)
	e.SetLive(true, false)
	e.Freeze(2500)
	s.Level(9, -31)
	time.Sleep(1500 * time.Millisecond)
	if f := fdr(s, 9); f > -1.9 {
		t.Fatalf("boosted during ringing: %.1f", f)
	}
}

func TestLostConsoleStopsMix(t *testing.T) {
	t.Parallel()
	e, s := rig(t)
	teach(e)
	e.SetLive(true, false)
	s.osc.Close()
	eventually(t, 6*time.Second, "auto-mix to stop", func() bool { return !e.live && e.note != "" }, e)
}

func diag(t *testing.T, e *Engine, n int, auto bool) Report {
	t.Helper()
	r, err := e.Doctor(n, auto)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestDoctorSwitchesAltToMain(t *testing.T) {
	t.Parallel()
	e, s := rig(t)
	e.DoctorStart(5)
	if r := diag(t, e, 5, true); r.Fix != nil || !strings.HasPrefix(r.Headline, "Listening") {
		t.Fatalf("acted before listening: %+v", r)
	}
	time.Sleep(3100 * time.Millisecond)
	if r := diag(t, e, 5, false); r.Fix == nil || r.Fix.ID != "main" {
		t.Fatalf("did not find the ALT input: %+v", r)
	}
	diag(t, e, 5, true)
	if s.Read(chAddr(5, "in/set/altsrc")) != 0 {
		t.Fatal("did not switch to MAIN")
	}
	time.Sleep(300 * time.Millisecond)
	if r := diag(t, e, 5, true); !r.Solved || len(r.Did) != 1 {
		t.Fatalf("not solved: %+v", r)
	}
}

func TestDoctorRestoresAuxPatchAndWalksChain(t *testing.T) {
	t.Parallel()
	e, s := rig(t)
	s.Put(chAddr(5, "in/set/altsrc"), 0)
	if _, err := e.SaveKnownGood(); err != nil {
		t.Fatal(err)
	}
	s.Put(chAddr(5, "in/conn/grp"), "AUX")
	s.Level(5, silence)
	time.Sleep(200 * time.Millisecond)
	e.DoctorStart(5)
	time.Sleep(3100 * time.Millisecond)
	diag(t, e, 5, true)
	if s.Read(chAddr(5, "in/conn/grp")) != "A" {
		t.Fatal("did not restore the known-good input")
	}
	time.Sleep(3100 * time.Millisecond)
	r := diag(t, e, 5, true)
	if len(r.Check) < 4 || !strings.Contains(r.Check[0], "volume knob") {
		t.Fatalf("no guitar checklist: %+v", r)
	}
	s.Level(20, -20) // plugged in to the wrong socket
	time.Sleep(200 * time.Millisecond)
	if r = diag(t, e, 5, true); !strings.Contains(r.Headline, "channel 20") {
		t.Fatalf("missed the wrong socket: %+v", r)
	}
	s.Level(5, -20)
	s.Put(chAddr(5, "mute"), 1)
	s.Put(chAddr(5, "fdr"), -144.0)
	time.Sleep(200 * time.Millisecond)
	for _, want := range []string{"unmute", "fader"} {
		r = diag(t, e, 5, true)
		if r.Fix == nil || r.Fix.ID != want {
			t.Fatalf("want %s, got %+v", want, r)
		}
		if err := e.ApplyFix(5, want); err != nil {
			t.Fatal(err)
		}
		time.Sleep(200 * time.Millisecond)
	}
	if r = diag(t, e, 5, true); !r.Solved || fdr(s, 5) != -8 {
		t.Fatalf("not solved at %.1f: %+v", fdr(s, 5), r)
	}
}

func TestDoctorRespectsNormalAltAndRemoteLock(t *testing.T) {
	t.Parallel()
	e, s := rig(t)
	if _, err := e.SaveKnownGood(); err != nil { // saved while channel 5 is on ALT on purpose
		t.Fatal(err)
	}
	e.DoctorStart(5)
	time.Sleep(3100 * time.Millisecond)
	diag(t, e, 5, true)
	if s.Read(chAddr(5, "in/set/altsrc")) != 1 {
		t.Fatal("switched a channel that normally uses ALT")
	}
	s.mu.Lock()
	s.Locked = true
	s.mu.Unlock()
	if err := e.ApplyFix(5, "main"); err == nil || !strings.Contains(err.Error(), "Remote Lock") {
		t.Fatalf("a refused change was not reported: %v", err)
	}
}

func TestEQApplyUndoAndRefusals(t *testing.T) {
	t.Parallel()
	e, s := rig(t)
	s.Put(chAddr(9, "eq/1g"), 2.0) // the operator's own band
	p, err := e.PlanEQ(9, []string{"muddy", "harsh"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.ApplyEQ(9, p.Filters); err != nil {
		t.Fatal(err)
	}
	if s.Read(chAddr(9, "eq/1g")) != 2.0 || s.Read(chAddr(9, "eq/2g")) != -3.0 || s.Read(chAddr(9, "eq/3f")) != 3200.0 {
		t.Fatal("EQ landed in the wrong bands")
	}
	if err := e.UndoEQ(9); err != nil {
		t.Fatal(err)
	}
	if s.Read(chAddr(9, "eq/2g")) != 0.0 || s.Read(chAddr(9, "eq/3f")) != 1800.0 {
		t.Fatal("undo did not restore the EQ")
	}
	s.Put(chAddr(9, "eq/mdl"), "PULSAR")
	if e.ApplyEQ(9, p.Filters) == nil {
		t.Fatal("wrote to a non-standard EQ model")
	}
}

func TestFitFindsBump(t *testing.T) {
	t.Parallel()
	var m []Band
	bump := Filter{400, 8, 1.4}
	for i := -14; i <= 12; i++ {
		f := 1000 * math.Pow(2, float64(i)/3)
		m = append(m, Band{f, -40 + interp(roomShape, f) + bump.response(f)})
	}
	got := fit(m, roomShape, 50, 14000, 8, 3, 0.8, 6)
	if len(got) == 0 || math.Abs(math.Log2(got[0].F/400)) > 0.34 || got[0].G > -4 {
		t.Fatalf("missed the bump: %+v", got)
	}
	worst := 0.0
	for _, b := range m {
		x := bump.response(b.F)
		for _, f := range got {
			x += f.response(b.F)
		}
		worst = max(worst, math.Abs(x))
	}
	if worst > 4 {
		t.Fatalf("still off by %.1f dB: %+v", worst, got)
	}
	for i := range m {
		m[i].DB = -40 + interp(roomShape, m[i].F)
	}
	if got := fit(m, roomShape, 50, 14000, 8, 3, 0.8, 6); len(got) != 0 {
		t.Fatalf("EQ'd a flat room: %+v", got)
	}
}

func TestParse(t *testing.T) {
	t.Parallel()
	names := map[int]string{4: "Elec Gtr", 9: "Lead Vox", 11: "Pastor"}
	for _, c := range []struct {
		in, kind string
		ch       int
		tone     string
	}{
		{"I plugged the guitar in on Chanel 5 but aren’t getting sound", "nosound", 5, ""},
		{"no sound on channel twelve", "nosound", 12, ""},
		{"Can't hear the pastor", "nosound", 11, ""},
		{"lead vox is muddy and harsh", "eq", 9, "muddy,harsh"},
		{"eq channel 4", "eq", 4, ""},
		{"channel 9 is too bright", "eq", 9, "harsh"},
		{"channel 9 sounds dull", "eq", 9, "dull"},
		{"what time is lunch", "unknown", 0, ""},
	} {
		if r := parse(c.in, names); r.Kind != c.kind || r.Ch != c.ch || strings.Join(r.Tone, ",") != c.tone {
			t.Errorf("%q: %+v", c.in, r)
		}
	}
}

func TestProtocolBytes(t *testing.T) {
	t.Parallel()
	r := meterRequest(0x1234, 0)
	if string(r[:13]) != "\xDF\xD3\xD3\x12\x34\xD4\x00\x00\x00\x01\xDC\xA0\x00" || string(r[len(r)-3:]) != "\xDE\xDF\xD1" {
		t.Fatalf("% x", r)
	}
	for _, b := range [][]byte{nil, {1}, []byte("/a"), []byte("/a\x00\x00,f\x00\x00\x01"), []byte("/a\x00\x00,s\x00\x00abcd")} {
		if _, _, err := oscDecode(b); err == nil && len(b) > 0 {
			t.Errorf("accepted bad packet %q", b)
		}
	}
}

func TestOtherWebsitesCannotControl(t *testing.T) {
	t.Parallel()
	e := newEngine(Store{t.TempDir()})
	h := e.handler(e.store, func() error { return nil }, func() {})
	for _, c := range []struct {
		host, origin, hdr string
		want              int
	}{{"127.0.0.1:8377", "", "1", 200}, {"127.0.0.1:8377", "http://evil.example", "1", 403}, {"evil.example", "", "1", 403}, {"127.0.0.1:8377", "", "", 403}} {
		r := httptest.NewRequest(http.MethodPost, "/api/live", strings.NewReader(`{"on":false}`))
		r.Host = c.host
		r.Header.Set("Origin", c.origin)
		r.Header.Set("X-Automixer", c.hdr)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != c.want {
			t.Errorf("%+v: %d", c, w.Code)
		}
	}
}
