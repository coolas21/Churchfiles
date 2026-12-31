package main

import (
	"fmt"
	"math"
	"strings"
	"sync"
	"time"
)

// Roles decide how a channel is treated. "off" means never touch it.
var roles = []string{"off", "lead", "backing", "speech", "drums", "bass", "guitar", "keys", "other"}

func isVoice(r string) bool { return r == "lead" || r == "backing" || r == "speech" }
func isBand(r string) bool  { return r != "off" && r != "" && !isVoice(r) }

func guessRole(name string) string {
	n := strings.ToLower(name)
	for _, g := range []struct{ role, words string }{
		{"speech", "pastor,speak,preach,host,lectern,pulpit,headset,lav,announce"},
		{"backing", "bgv,backing,harmony,choir"},
		{"lead", "vox,vocal,voc,lead v,singer,worship l"},
		{"drums", "kick,snare,tom,hat,overhead,drum,cym,ride,perc,cajon"},
		{"guitar", "gtr,guitar,acou,elec"},
		{"bass", "bass"},
		{"keys", "key,piano,synth,organ,pad"},
	} {
		for _, w := range strings.Split(g.words, ",") {
			if strings.Contains(n, w) {
				return g.role
			}
		}
	}
	return "off"
}

type sent struct {
	db float64
	at time.Time
}

type channel struct {
	name             string
	fdr              float64
	muted            bool
	fdrKnown         bool
	in, out, gateG   float64   // live meter values, dB
	fast             float64   // smoothed power over about 0.1 s
	short, slow      float64   // the same over 0.4 s and 8 s
	askAt            time.Time // when we asked for the fader position before a move
	lastActive       time.Time
	lastHeard        time.Time // any input above -55 dB
	anchor, offset   float64   // operator's fader position, and our ride on top of it
	armed            bool
	pauseUntil       time.Time
	seen             time.Time
	recent           []sent
	learnP, learnSec float64
	earSends         []int // in-ear buses this channel feeds after its fader
}

type Engine struct {
	mu        sync.Mutex
	set       Settings
	store     Store
	wing      *Wing
	ch        [numCh + 1]channel
	live      bool
	lastMeter time.Time
	learnEnd  time.Time
	learning  bool
	margP     float64
	margSec   float64
	duck      float64
	freezeTil time.Time
	note      string
	log       []string
	eqUndo    map[int][]eqWrite
	docs      map[int]*docSession
	sim       bool
}

func newEngine(st Store) *Engine {
	return &Engine{set: st.load(), store: st, eqUndo: map[int][]eqWrite{}, docs: map[int]*docSession{}}
}

// useStore switches between the real desk's settings and the practice ones,
// so practising never changes what was learned on Sunday.
func (e *Engine) useStore(st Store, practice bool) {
	e.SetLive(false, false)
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.store == st {
		return
	}
	if e.wing != nil {
		e.wing.Close()
		e.wing = nil
	}
	e.store, e.set, e.sim = st, st.load(), practice
	e.eqUndo, e.docs = map[int][]eqWrite{}, map[int]*docSession{}
	if practice {
		e.set.MetersOK = true
		if !e.set.EarsChosen {
			e.set.EarsChosen, e.set.EarBuses = true, []int{1, 2, 3, 4, 5, 6, 7, 8, 9}
		}
	}
}

func toP(db float64) float64 { return math.Pow(10, db/10) }
func toDB(p float64) float64 {
	if p < 1e-13 {
		return silence
	}
	return 10 * math.Log10(p)
}

func (e *Engine) addLog(s string) { // caller holds mu
	e.log = append(e.log, time.Now().Format("3:04:05 PM")+"  "+s)
	if len(e.log) > 60 {
		e.log = e.log[len(e.log)-60:]
	}
}

func (e *Engine) label(n int) string {
	if s := e.ch[n].name; s != "" {
		return fmt.Sprintf("channel %d (%s)", n, s)
	}
	return fmt.Sprintf("channel %d", n)
}

func (e *Engine) conf(n int) *ChSetting {
	if c := e.set.Channels[n]; c != nil {
		return c
	}
	return &ChSetting{Role: "off"} // not stored, so a later name can still suggest a role
}

func chAddr(n int, p string) string { return fmt.Sprintf("/ch/%d/%s", n, p) }

func (e *Engine) Connect(host string, oscPort, natPort int) error {
	w, err := dialWing(host, oscPort, natPort, e.onMeters)
	if err != nil {
		return err
	}
	e.mu.Lock()
	if e.wing != nil {
		e.wing.Close()
	}
	e.wing, e.live, e.learning = w, false, false
	for i := range e.ch {
		e.ch[i] = channel{fdr: -144, in: silence, out: silence}
	}
	if !e.sim && e.set.WingIP != host {
		e.set.WingIP, e.set.MetersOK = host, false
	}
	e.mu.Unlock()
	e.refresh(w)
	e.save()
	go e.run(w)
	return nil
}

// refresh reads names and in-ear sends, which change rarely.
func (e *Engine) refresh(w *Wing) {
	var ask []string
	for n := 1; n <= numCh; n++ {
		ask = append(ask, chAddr(n, "name"), chAddr(n, "fdr"), chAddr(n, "mute"))
		for b := 1; b <= 16; b++ {
			ask = append(ask, chAddr(n, fmt.Sprintf("send/%d/on", b)), chAddr(n, fmt.Sprintf("send/%d/mode", b)))
		}
	}
	got := w.GetMany(ask)
	e.mu.Lock()
	defer e.mu.Unlock()
	for n := 1; n <= numCh; n++ {
		if v, ok := got[chAddr(n, "name")]; ok {
			e.ch[n].name = v.Str
			if e.set.Channels[n] == nil {
				if r := guessRole(v.Str); r != "off" {
					e.set.Channels[n] = &ChSetting{Role: r, Ride: true}
				}
			}
		}
	}
	e.findEarSends(w)
}

// findEarSends marks channels whose fader moves would be heard in somebody's
// ears. A send we could not read counts as one, to stay on the safe side.
func (e *Engine) findEarSends(w *Wing) { // caller holds mu
	for n := 1; n <= numCh; n++ {
		e.ch[n].earSends = nil
		for _, b := range e.set.EarBuses {
			on, ok1 := w.Cached(chAddr(n, fmt.Sprintf("send/%d/on", b)))
			mode, ok2 := w.Cached(chAddr(n, fmt.Sprintf("send/%d/mode", b)))
			if !ok1 || !ok2 || (on.Num != 0 && !strings.EqualFold(mode.Str, "PRE")) {
				e.ch[n].earSends = append(e.ch[n].earSends, b)
			}
		}
	}
}

func (e *Engine) save() {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.store.save(e.set); err != nil {
		e.note = "Could not save settings: " + err.Error()
	}
}

func (e *Engine) onMeters(m [][wordsPerCh]float64) {
	now := time.Now()
	e.mu.Lock()
	defer e.mu.Unlock()
	dt := now.Sub(e.lastMeter).Seconds()
	e.lastMeter = now
	if dt > 0.5 || dt <= 0 {
		dt = 0.02
	}
	for i, w := range m {
		c := &e.ch[i+1]
		c.in, c.out, c.gateG = max(w[0], w[1]), max(w[2], w[3]), w[5]
		if c.in > -55 {
			c.lastHeard = now
		}
		p := toP(c.in)
		c.fast += (p - c.fast) * (1 - math.Exp(-dt/0.1))
		c.short += (p - c.short) * (1 - math.Exp(-dt/0.4))
		if e.active(i + 1) {
			c.lastActive = now
			if c.slow == 0 {
				c.slow = p
			}
			c.slow += (p - c.slow) * (1 - math.Exp(-dt/8))
			if e.learning {
				c.learnP += p * dt
				c.learnSec += dt
			}
		}
	}
	if e.learning {
		if v, b, ok := e.balance(false); ok {
			e.margP += (v - b) * dt
			e.margSec += dt
		}
		if now.After(e.learnEnd) {
			e.finishLearn()
		}
	}
	e.ride(now, dt)
}

// active: is the performer actually playing? Bleed from the stage sits well
// under the learned level, so it does not count and never gets raised.
func (e *Engine) active(n int) bool {
	l := toDB(min(e.ch[n].short, e.ch[n].fast))
	if s := e.conf(n); s.HasRef && !e.learning {
		return l > s.Ref-15
	}
	return l > -50
}

// balance is the lead-vocal and band level in the main mix, at the operator's
// own fader positions. withRide adds our vocal ride.
func (e *Engine) balance(withRide bool) (voc, band float64, ok bool) {
	var v, b float64
	for n := 1; n <= numCh; n++ {
		c, s := &e.ch[n], e.conf(n)
		if !c.fdrKnown || c.muted || !e.active(n) {
			continue
		}
		f := c.fdr
		if c.armed {
			f = c.anchor
		}
		if s.Role == "lead" {
			if withRide && c.armed {
				f += c.offset
			}
			v += c.short * toP(f)
		} else if isBand(s.Role) {
			b += c.short * toP(f)
		}
	}
	return toDB(v), toDB(b), v > 0 && b > 0
}

func (e *Engine) StartLearn(sec int) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.wing == nil {
		return fmt.Errorf("connect to the WING first")
	}
	if e.live {
		return fmt.Errorf("stop the auto-mix before learning")
	}
	for i := range e.ch {
		e.ch[i].learnP, e.ch[i].learnSec = 0, 0
	}
	e.margP, e.margSec = 0, 0
	e.learning, e.learnEnd = true, time.Now().Add(time.Duration(clamp(float64(sec), 5, 300))*time.Second)
	e.addLog("Learning the mix")
	return nil
}

func (e *Engine) finishLearn() { // caller holds mu
	e.learning = false
	got := 0
	for n := 1; n <= numCh; n++ {
		if c := &e.ch[n]; c.learnSec >= 3 && e.conf(n).Role != "off" {
			s := e.conf(n)
			s.Ref, s.HasRef = toDB(c.learnP/c.learnSec), true
			c.slow = toP(s.Ref)
			got++
		}
	}
	if e.margSec >= 3 {
		e.set.Margin, e.set.MarginKnown = e.margP/e.margSec, true
	}
	e.addLog(fmt.Sprintf("Learned %d channels", got))
	go e.save()
}

func (e *Engine) blocked(n int) string { // why this channel will not be ridden
	c, s := &e.ch[n], e.conf(n)
	switch {
	case s.Role == "off" || s.Role == "":
		return "no role set"
	case !s.Ride:
		return "ride is switched off"
	case len(c.earSends) > 0:
		return fmt.Sprintf("feeds in-ear bus %s after the fader", strings.Trim(strings.ReplaceAll(fmt.Sprint(c.earSends), " ", ", "), "[]"))
	case !s.HasRef:
		return "not learned yet"
	case !c.fdrKnown:
		return "waiting for the fader position"
	case c.muted:
		return "muted"
	case c.fdr < -40 && !c.armed:
		return "fader is down"
	}
	return ""
}

func (e *Engine) SetLive(on, restore bool) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !on {
		if e.live {
			e.addLog("Auto-mix stopped")
		}
		e.live = false
		for n := 1; n <= numCh; n++ {
			c := &e.ch[n]
			if restore && c.armed && !c.muted && e.wing != nil && math.Abs(c.offset) > 0.05 {
				e.sendFader(n, c.anchor)
			}
			c.armed, c.offset = false, 0
		}
		return nil
	}
	switch {
	case e.wing == nil:
		return fmt.Errorf("connect to the WING first")
	case !e.set.MetersOK:
		return fmt.Errorf("do the meter check in Setup first, so the app cannot ride the wrong channel")
	case !e.set.EarsChosen:
		return fmt.Errorf("tell the app which buses are in-ear mixes in Setup first")
	case e.learning:
		return fmt.Errorf("wait for learning to finish")
	}
	n := 0
	for i := 1; i <= numCh; i++ {
		if e.blocked(i) == "" {
			n++
		}
	}
	if n == 0 {
		return fmt.Errorf("no channel is ready to ride yet. Set roles, then learn the mix")
	}
	for i := range e.ch { // start from exactly where the faders are now
		e.ch[i].armed, e.ch[i].offset, e.ch[i].recent = false, 0, nil
	}
	e.live, e.duck, e.note = true, 0, ""
	e.addLog("Auto-mix started")
	return nil
}

func (e *Engine) sendFader(n int, db float64) { // caller holds mu
	now := time.Now()
	c := &e.ch[n]
	c.recent = append(c.recent, sent{db, now})
	e.wing.Send(chAddr(n, "fdr"), db)
}

func approach(cur, want, maxStep float64) float64 {
	return cur + clamp(want-cur, -maxStep, maxStep)
}

func deadband(x, d float64) float64 {
	if math.Abs(x) <= d {
		return 0
	}
	return x - math.Copysign(d, x)
}

// ride works out and (when live) sends the next small fader moves. It runs for
// every meter packet, so if meters stop, every fader simply holds still.
func (e *Engine) ride(now time.Time, dt float64) { // caller holds mu
	if e.wing == nil || e.learning {
		return
	}
	frozen := now.Before(e.freezeTil)
	duck := 0.0
	if e.set.MarginKnown {
		if v, b, ok := e.balance(true); ok {
			duck = clamp(deadband(e.set.Margin-(v-b), 1), 0, e.set.BandDuck)
		}
	}
	e.duck = approach(e.duck, duck, 1.5*dt)

	for n := 1; n <= numCh; n++ {
		c, s := &e.ch[n], e.conf(n)
		if e.blocked(n) != "" {
			c.armed, c.offset = false, 0
			continue
		}
		if !c.armed {
			c.armed, c.anchor, c.offset = true, c.fdr, 0
		}
		if now.Before(c.pauseUntil) {
			continue
		}
		var want, up, down float64
		if isVoice(s.Role) {
			up, down = 3, 6
			if e.active(n) && c.fast < c.short/4 {
				want = c.offset // a phrase is ending: do not chase the fade-out upward
			} else if e.active(n) {
				want = clamp(e.set.Strength*deadband(s.Ref-toDB(c.short), 1), -e.set.VocalDown, e.set.VocalUp)
			} else if now.Sub(c.lastActive) < 2*time.Second {
				want = c.offset
			} else { // nobody singing: give back any boost so an open mic is not left hot
				want, up, down = 0, 1, 1
			}
		} else {
			up, down = 1.5, 1.5
			lev := 0.0
			if now.Sub(c.lastActive) < 2*time.Second {
				lev = clamp(e.set.Strength*deadband(s.Ref-toDB(c.slow), 1), -e.set.BandRange, e.set.BandRange)
			}
			want = lev - e.duck
		}
		// The ceiling limits our boosts; it never pulls down an operator's own setting.
		want = min(want, max(0, e.set.FaderCeil-c.anchor))
		if frozen {
			want = min(want, c.offset)
		}
		step := up
		if want < c.offset {
			step = down
		}
		c.offset = approach(c.offset, want, step*dt)
		if !e.live {
			continue
		}
		last := sent{db: c.anchor}
		if k := len(c.recent); k > 0 {
			last = c.recent[k-1]
		}
		t := c.anchor + c.offset
		if math.Abs(t-last.db) < 0.15 || now.Sub(last.at) < 80*time.Millisecond {
			continue
		}
		// Look before every move: ask where the fader is, and only write once the
		// answer shows nobody has touched it since our last move.
		v, _ := e.wing.Cached(chAddr(n, "fdr"))
		if c.askAt.IsZero() || (v.At.Before(c.askAt) && now.Sub(c.askAt) > 300*time.Millisecond) {
			c.askAt = now
			e.wing.Ask(chAddr(n, "fdr"))
			continue
		}
		if v.At.Before(c.askAt) {
			continue
		}
		c.askAt, c.seen = time.Time{}, v.At
		e.onFader(n, v)
		if now.After(c.pauseUntil) {
			e.sendFader(n, t)
		}
	}
}

// onFader handles a fader position read back from the console. If it is not
// where we recently put it, a person moved it: their position becomes the new
// starting point and the app keeps its hands off that channel for a while.
func (e *Engine) onFader(n int, v Value) { // caller holds mu
	c := &e.ch[n]
	c.fdr, c.fdrKnown = v.Num, true
	if !c.armed || !e.live {
		if c.armed && math.Abs(v.Num-c.anchor) > 0.05 {
			c.anchor = v.Num
		}
		c.recent = nil
		return
	}
	if time.Now().Before(c.pauseUntil) && math.Abs(v.Num-c.anchor) > 0.05 {
		c.anchor, c.pauseUntil = v.Num, time.Now().Add(6*time.Second) // still moving it
		return
	}
	lo, hi := c.anchor, c.anchor
	if k := len(c.recent); k > 0 {
		lo, hi = c.recent[k-1].db, c.recent[k-1].db
		for i := k - 1; i >= 0; i-- {
			lo, hi = min(lo, c.recent[i].db), max(hi, c.recent[i].db)
			if v.At.Sub(c.recent[i].at) > 250*time.Millisecond { // include one older value
				c.recent = c.recent[i:]
				break
			}
		}
	}
	tol := 0.4
	if v.Num < -20 {
		tol = 1.2 // fader steps are coarser low down
	}
	if v.Num < lo-tol || v.Num > hi+tol {
		c.anchor, c.offset, c.recent = v.Num, 0, nil
		c.pauseUntil = time.Now().Add(6 * time.Second)
		e.addLog(fmt.Sprintf("You moved %s to %.1f dB, so that is its new home", e.label(n), v.Num))
	}
}

// run polls fader and mute positions and notices a lost connection.
func (e *Engine) run(w *Wing) {
	t := time.NewTicker(100 * time.Millisecond)
	defer t.Stop()
	for tick := 0; ; tick++ {
		select {
		case <-w.done:
			return
		case <-t.C:
		}
		e.mu.Lock()
		for n := 1; n <= numCh; n++ {
			c := &e.ch[n]
			if v, ok := w.Cached(chAddr(n, "mute")); ok {
				c.muted = v.Num != 0
			}
			if v, ok := w.Cached(chAddr(n, "fdr")); ok && v.At.After(c.seen) {
				c.seen = v.At
				e.onFader(n, v)
			}
		}
		if e.live && !w.Alive() {
			e.live = false
			for i := range e.ch {
				e.ch[i].armed, e.ch[i].offset = false, 0
			}
			e.note = "Lost the WING, so the auto-mix stopped. Faders stay where they are."
			e.addLog(e.note)
		}
		e.mu.Unlock()
		for n := 1; n <= numCh; n++ { // each channel three times a second
			if n%3 == tick%3 {
				w.Ask(chAddr(n, "fdr"))
				w.Ask(chAddr(n, "mute"))
			}
		}
	}
}

// Freeze stops all boosts for a few seconds after the room mic hears ringing.
func (e *Engine) Freeze(hz float64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if time.Now().After(e.freezeTil) {
		e.addLog(fmt.Sprintf("Possible ringing near %.0f Hz. Boosts paused", hz))
	}
	e.freezeTil = time.Now().Add(6 * time.Second)
}
