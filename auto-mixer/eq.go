package main

import (
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

type Filter struct {
	F float64 `json:"f"`
	G float64 `json:"g"`
	Q float64 `json:"q"`
}

type Band struct {
	F  float64 `json:"f"`
	DB float64 `json:"db"`
}

// response is the gain in dB of a peaking filter at frequency f (RBJ, 48 kHz).
func (p Filter) response(f float64) float64 {
	const fs = 48000
	a := math.Pow(10, p.G/40)
	w0 := 2 * math.Pi * p.F / fs
	al := math.Sin(w0) / (2 * p.Q)
	c0 := math.Cos(w0)
	w := 2 * math.Pi * f / fs
	mag := func(b0, b1, b2 float64) float64 {
		re := b0 + b1*math.Cos(w) + b2*math.Cos(2*w)
		im := b1*math.Sin(w) + b2*math.Sin(2*w)
		return re*re + im*im
	}
	return 10 * math.Log10(mag(1+al*a, -2*c0, 1-al*a)/mag(1+al/a, -2*c0, 1-al/a))
}

func interp(pts [][2]float64, f float64) float64 {
	if f <= pts[0][0] {
		return pts[0][1]
	}
	for i := 1; i < len(pts); i++ {
		if f <= pts[i][0] {
			t := math.Log(f/pts[i-1][0]) / math.Log(pts[i][0]/pts[i-1][0])
			return pts[i-1][1] + t*(pts[i][1]-pts[i-1][1])
		}
	}
	return pts[len(pts)-1][1]
}

// Broad "usually sounds balanced" shapes, per third-octave band. They are
// starting points for finding what sticks out, not rules.
var roleShape = map[string][][2]float64{
	"voice":  {{100, -6}, {200, 0}, {500, 0}, {1000, -4}, {2500, -7}, {5000, -11}, {10000, -17}},
	"guitar": {{80, -4}, {150, 0}, {500, -1}, {1500, -4}, {4000, -9}, {10000, -18}},
	"bass":   {{40, -2}, {80, 0}, {200, -3}, {600, -11}, {2000, -19}, {5000, -28}},
	"keys":   {{60, -4}, {200, 0}, {600, -2}, {2000, -7}, {5000, -13}, {10000, -20}},
}

// roomShape is a gentle house curve: full lows, slightly softer highs.
var roomShape = [][2]float64{{40, 4}, {100, 3}, {250, 1}, {1000, 0}, {4000, -1}, {10000, -4}, {16000, -7}}

func shapeFor(role string) ([][2]float64, float64, float64) {
	switch {
	case isVoice(role):
		return roleShape["voice"], 120, 10000
	case role == "bass":
		return roleShape["bass"], 45, 4000
	case role == "guitar":
		return roleShape["guitar"], 90, 8000
	case role == "keys":
		return roleShape["keys"], 70, 8000
	}
	return nil, 0, 0
}

// fit finds a few broad filters that move the measurement toward the target.
// It prefers cuts, and never chases narrow holes, which EQ cannot fill.
func fit(meas []Band, shape [][2]float64, lo, hi, maxCut, maxBoost, amount float64, count int) []Filter {
	var fs, err []float64
	for _, b := range meas {
		if b.F >= lo && b.F <= hi && !math.IsNaN(b.DB) && !math.IsInf(b.DB, 0) {
			fs = append(fs, b.F)
			err = append(err, b.DB-interp(shape, b.F))
		}
	}
	if len(fs) < 8 {
		return nil
	}
	s := append([]float64{}, err...) // line up overall loudness using the median
	sort.Float64s(s)
	med := s[len(s)/2]
	for i := range err {
		err[i] -= med
	}
	var out []Filter
	for len(out) < count {
		best, score := -1, 2.5
		sm := make([]float64, len(err))
		for i := range err {
			a, b := max(0, i-1), min(len(err)-1, i+1)
			sm[i] = (err[a] + 2*err[i] + err[b]) / 4
			sc := sm[i]
			if sc < 0 {
				sc = -sc / 2
			}
			if sc > score {
				used := false
				for _, f := range out {
					used = used || math.Abs(math.Log2(f.F/fs[i])) < 0.3
				}
				if !used {
					best, score = i, sc
				}
			}
		}
		if best < 0 {
			break
		}
		pk := sm[best]
		l, r := best, best
		for l > 0 && sm[l-1]/pk > 0.5 {
			l--
		}
		for r < len(sm)-1 && sm[r+1]/pk > 0.5 {
			r++
		}
		oct := math.Log2(fs[r]/fs[l]) + 1.0/3
		q := clamp(math.Sqrt(math.Pow(2, oct))/(math.Pow(2, oct)-1), 0.7, 4)
		f := Filter{F: fs[best], G: math.Round(clamp(-pk*amount, -maxCut, maxBoost)*2) / 2, Q: math.Round(q*10) / 10}
		for i := range err {
			err[i] += f.response(fs[i])
		}
		if f.G == 0 {
			break
		}
		out = append(out, f)
	}
	return out
}

// --- Requests in plain words ---

var numWords = strings.Split("one two three four five six seven eight nine ten eleven twelve thirteen fourteen fifteen sixteen seventeen eighteen nineteen twenty", " ")

type Request struct {
	Kind string   `json:"kind"` // nosound, eq, unknown
	Ch   int      `json:"ch"`
	Tone []string `json:"tone"`
}

type tone struct {
	word string
	re   *regexp.Regexp
	fl   Filter
}

var tones = []tone{
	{"boomy", regexp.MustCompile(`\bboom`), Filter{125, -3, 1.2}},
	{"muddy", regexp.MustCompile(`\bmud|\bless mud`), Filter{300, -3, 1.2}},
	{"boxy", regexp.MustCompile(`\bbox`), Filter{500, -3, 1.4}},
	{"nasal", regexp.MustCompile(`\bnasal|\bhonk`), Filter{1000, -3, 1.6}},
	{"harsh", regexp.MustCompile(`\bharsh|\bshrill|\bpiercing|too bright|less bright`), Filter{3200, -3, 1.4}},
	{"sharp S sounds", regexp.MustCompile(`\bsibil|\bess(es|y)\b|\bhiss`), Filter{7000, -3, 2}},
	{"thin", regexp.MustCompile(`\bthin|\bwarm|\bfuller`), Filter{200, 2, 1}},
	{"dull", regexp.MustCompile(`\bdull|\bmuffled|\bbright|\bclear|\bclarity|\bcrisp|\bpresence|understand`), Filter{4500, 2, 0.9}},
}

var (
	chNum  = regexp.MustCompile(`\b(?:ch|chan+el+|chanel|input|number)\.?\s*#?(\d+)\b`)
	anyNum = regexp.MustCompile(`\b(\d+)\b`)
	noSnd  = regexp.MustCompile(`no sound|no signal|not? (?:getting|hearing|working|coming)|n[o']?t (?:get|hear|work|com)|can'?t hear|cannot hear|nothing|plugged|isn'?t working|silent|\bdead\b`)
	eqAsk  = regexp.MustCompile(`\beq\b|equali|\btone\b|sound(s|ing)? (?:better|bad)`)
)

// parse understands short requests without needing the internet. names maps
// channel numbers to their names on the desk.
func parse(text string, names map[int]string) Request {
	t := strings.ToLower(strings.ReplaceAll(text, "’", "'"))
	for i := len(numWords) - 1; i >= 0; i-- {
		t = regexp.MustCompile(`\b`+numWords[i]+`\b`).ReplaceAllString(t, strconv.Itoa(i+1))
	}
	r := Request{Kind: "unknown", Tone: []string{}}
	for _, re := range []*regexp.Regexp{chNum, anyNum} {
		if m := re.FindStringSubmatch(t); m != nil {
			if n, _ := strconv.Atoi(m[1]); n >= 1 && n <= numCh {
				r.Ch = n
				break
			}
		}
	}
	if r.Ch == 0 { // by name; an unclear match is left for the person to choose
		best, hits := 0, 0
		for n, name := range names {
			l := strings.ToLower(strings.TrimSpace(name))
			if len(l) >= 2 && regexp.MustCompile(`\b`+regexp.QuoteMeta(l)+`\b`).MatchString(t) {
				if len(l) > best {
					best, hits, r.Ch = len(l), 1, n
				} else if len(l) == best {
					hits++
				}
			}
		}
		if hits > 1 {
			r.Ch = 0
		}
	}
	for _, x := range tones {
		if x.re.MatchString(t) {
			if x.word == "dull" && regexp.MustCompile(`too bright|less bright`).MatchString(t) {
				continue
			}
			r.Tone = append(r.Tone, x.word)
		}
	}
	switch {
	case noSnd.MatchString(t) && len(r.Tone) == 0:
		r.Kind = "nosound"
	case eqAsk.MatchString(t) || len(r.Tone) > 0:
		r.Kind = "eq"
	}
	return r
}

// --- Channel EQ on the WING ---

type eqWrite struct {
	addr string
	val  any
}

type EQPlan struct {
	Ch      int      `json:"ch"`
	Filters []Filter `json:"filters"`
	Note    string   `json:"note"`
}

func (e *Engine) PlanEQ(n int, words []string, meas []Band) (EQPlan, error) {
	e.mu.Lock()
	role := e.conf(n).Role
	e.mu.Unlock()
	p := EQPlan{Ch: n, Filters: []Filter{}}
	for _, w := range words {
		for _, t := range tones {
			if t.word == w && len(p.Filters) < 4 {
				p.Filters = append(p.Filters, t.fl)
			}
		}
	}
	switch {
	case len(p.Filters) > 0:
		p.Note = "Based on the words you used."
	case len(meas) > 0:
		shape, lo, hi := shapeFor(role)
		if shape == nil {
			return p, fmt.Errorf("listening EQ works for vocals, speech, guitar, bass and keys. Set this channel's role in Setup, or describe the sound, such as \"boomy\"")
		}
		p.Filters = append(p.Filters, fit(meas, shape, lo, hi, 5, 2, 0.6, 4)...)
		p.Note = "Based on what the Mac heard."
		if len(p.Filters) == 0 {
			p.Note = "Nothing sticks out. I would leave the EQ alone."
		}
	default:
		return p, fmt.Errorf("listen to the channel first, or describe the sound, such as \"muddy\" or \"harsh\"")
	}
	return p, nil
}

// ApplyEQ writes filters into unused bands of the channel's standard EQ, so
// anything already dialled in stays put. UndoEQ puts everything back.
func (e *Engine) ApplyEQ(n int, fl []Filter) error {
	e.mu.Lock()
	w := e.wing
	e.mu.Unlock()
	if w == nil {
		return fmt.Errorf("connect to the WING first")
	}
	ask := []string{chAddr(n, "eq/on"), chAddr(n, "eq/mdl")}
	for b := 1; b <= 4; b++ {
		for _, p := range "gfq" {
			ask = append(ask, chAddr(n, fmt.Sprintf("eq/%d%c", b, p)))
		}
	}
	v := w.GetMany(ask)
	if len(v) != len(ask) {
		return fmt.Errorf("the WING did not answer with this channel's EQ, so nothing was changed")
	}
	if m := v[chAddr(n, "eq/mdl")].Str; !strings.EqualFold(m, "STD") {
		return fmt.Errorf("this channel uses the %s EQ model. The app only adjusts the WING's standard EQ, so nothing was changed", m)
	}
	eqOn := v[chAddr(n, "eq/on")].Num != 0
	var free []int
	for b := 1; b <= 4; b++ {
		if math.Abs(v[chAddr(n, fmt.Sprintf("eq/%dg", b))].Num) < 0.25 {
			free = append(free, b)
		} else if !eqOn {
			return fmt.Errorf("this channel's EQ is switched off but has settings in it, so turning it on would change more than you asked. Clear it on the WING first")
		}
	}
	if len(fl) == 0 || len(fl) > len(free) {
		return fmt.Errorf("this needs %d free EQ bands and the channel has %d, so nothing was changed", len(fl), len(free))
	}
	var undo []eqWrite
	put := func(p string, val any, old any) error {
		undo = append([]eqWrite{{chAddr(n, p), old}}, undo...)
		return w.Set(chAddr(n, p), val)
	}
	var err error
	for i, f := range fl {
		if f.F < 20 || f.F > 20000 || math.Abs(f.G) > 6 || f.Q < 0.5 || f.Q > 8 {
			err = fmt.Errorf("that EQ setting is outside safe limits")
			break
		}
		for _, x := range []struct {
			p string
			v float64
		}{{"f", f.F}, {"q", f.Q}, {"g", f.G}} { // gain last, so nothing sweeps
			a := fmt.Sprintf("eq/%d%s", free[i], x.p)
			if err = put(a, x.v, v[chAddr(n, a)].Num); err != nil {
				break
			}
		}
		if err != nil {
			break
		}
	}
	if err == nil && !eqOn {
		err = put("eq/on", 1, 0)
	}
	if err != nil {
		for _, u := range undo {
			w.Set(u.addr, u.val)
		}
		return fmt.Errorf("%w. The EQ was put back as it was", err)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.eqUndo[n] = append(undo, e.eqUndo[n]...)
	e.addLog("Changed the EQ on " + e.label(n))
	return nil
}

func (e *Engine) UndoEQ(n int) error {
	e.mu.Lock()
	w, undo := e.wing, e.eqUndo[n]
	e.mu.Unlock()
	if w == nil || len(undo) == 0 {
		return fmt.Errorf("there is no EQ change to undo on this channel")
	}
	for _, u := range undo {
		if err := w.Set(u.addr, u.val); err != nil {
			return err
		}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.eqUndo, n)
	e.addLog("Undid the EQ on " + e.label(n))
	return nil
}
