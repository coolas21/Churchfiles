package main

import (
	"fmt"
	"math"
	"strings"
	"time"
)

// The soundcheck helper: "I plugged into channel 5 and there's no sound".
// It is run again every couple of seconds while the musician plays, and each
// time reports the first thing that is wrong, following the signal from the
// input socket to the main speakers.

type Fix struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

type Step struct {
	OK   bool   `json:"ok"`
	Text string `json:"text"`
}

type Report struct {
	Ch       int      `json:"ch"`
	Name     string   `json:"name"`
	Solved   bool     `json:"solved"`
	Headline string   `json:"headline"`
	Steps    []Step   `json:"steps"`
	Fix      *Fix     `json:"fix"`
	Check    []string `json:"check"` // things to try by hand, in order
	Did      []string `json:"did"`
	Level    float64  `json:"level"`
}

type docSession struct {
	start  time.Time
	before [numCh + 1]bool // channels that already had signal
	peak   float64
	peakAt time.Time
	tried  map[string]bool
	did    []string
}

func (e *Engine) DoctorStart(n int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	d := &docSession{start: time.Now(), peak: silence, tried: map[string]bool{}}
	for i := 1; i <= numCh; i++ {
		d.before[i] = time.Since(e.ch[i].lastHeard) < 3*time.Second
	}
	e.docs[n] = d
}

func doctorAddrs(n int) []string {
	var a []string
	for _, p := range []string{"in/set/srcauto", "in/set/altsrc", "in/set/trim", "in/conn/grp", "in/conn/in",
		"in/conn/altgrp", "in/conn/altin", "mute", "fdr", "main/1/on", "main/1/lvl", "gate/on", "tags"} {
		a = append(a, chAddr(n, p))
	}
	return append(a, "/io/altsw", "/main/1/mute", "/main/1/fdr")
}

func hasPreamp(grp string) bool {
	switch strings.ToUpper(grp) {
	case "LCL", "A", "B", "C":
		return true
	}
	return false
}

func sourceName(grp string, in int) string {
	switch g := strings.ToUpper(grp); g {
	case "LCL":
		return fmt.Sprintf("input %d on the back of the WING", in)
	case "A", "B", "C":
		return fmt.Sprintf("stage box socket %d (AES50 %s)", in, g)
	case "AUX":
		return fmt.Sprintf("AUX input %d on the WING", in)
	case "OFF", "":
		return "nothing"
	default:
		return fmt.Sprintf("%s input %d", g, in)
	}
}

// Doctor looks at one channel. auto lets it switch ALT/AUX back to MAIN itself.
func (e *Engine) Doctor(n int, auto bool) (Report, error) {
	e.mu.Lock()
	w, d := e.wing, e.docs[n]
	e.mu.Unlock()
	if w == nil {
		return Report{}, fmt.Errorf("connect to the WING first")
	}
	if d == nil {
		e.DoctorStart(n)
		e.mu.Lock()
		d = e.docs[n]
		e.mu.Unlock()
	}
	v := w.GetMany(doctorAddrs(n))
	at := func(p string) Value { return v[chAddr(n, p)] }
	for _, p := range []string{"in/set/altsrc", "in/conn/grp", "in/conn/in", "mute", "fdr"} {
		if _, ok := v[chAddr(n, p)]; !ok {
			return Report{}, fmt.Errorf("the WING did not answer about channel %d. Check the network and try again", n)
		}
	}
	grp, in := at("in/conn/grp").Str, int(at("in/conn/in").Num)
	src := fmt.Sprintf("/io/in/%s/%d/", grp, in)
	if !strings.EqualFold(grp, "OFF") {
		srcAsk := []string{src + "mute"}
		if hasPreamp(grp) {
			srcAsk = append(srcAsk, src+"g", src+"vph")
		}
		for a, x := range w.GetMany(srcAsk) {
			v[a] = x
		}
	}
	tags := at("tags").Str
	groups := groupAddrs(tags)
	for a, x := range w.GetMany(groups) {
		v[a] = x
	}

	e.mu.Lock()
	r, autoID := e.diagnose(n, d, v, grp, in, groups, auto)
	if autoID != "" {
		d.tried[autoID] = true
	}
	e.mu.Unlock()
	if autoID != "" {
		if err := e.ApplyFix(n, autoID); err != nil {
			return Report{}, err
		}
		return e.Doctor(n, false)
	}
	return r, nil
}

// groupAddrs lists the DCA and mute-group settings named in a channel's tags
// (such as "#D1,#M2").
func groupAddrs(tags string) []string {
	var out []string
	for _, t := range strings.FieldsFunc(tags, func(r rune) bool { return r == ',' || r == ' ' }) {
		var k int
		if _, err := fmt.Sscanf(t, "#D%d", &k); err == nil {
			out = append(out, fmt.Sprintf("/dca/%d/mute", k), fmt.Sprintf("/dca/%d/fdr", k))
		} else if _, err := fmt.Sscanf(t, "#M%d", &k); err == nil {
			out = append(out, fmt.Sprintf("/mgrp/%d/mute", k))
		}
	}
	return out
}

func (e *Engine) diagnose(n int, d *docSession, v map[string]Value, grp string, in int, groups []string, auto bool) (Report, string) {
	now := time.Now()
	c := &e.ch[n]
	if c.in >= d.peak || now.Sub(d.peakAt) > 4*time.Second {
		d.peak, d.peakAt = c.in, now
	}
	good := e.set.KnownGood
	at := func(p string) Value { return v[chAddr(n, p)] }
	r := Report{Ch: n, Name: c.name, Level: d.peak, Did: d.did}
	ok := func(s string) { r.Steps = append(r.Steps, Step{true, s}) }
	stop := func(step, headline string, f *Fix, check ...string) (Report, string) {
		r.Steps = append(r.Steps, Step{false, step})
		r.Headline, r.Fix, r.Check = headline, f, check
		return r, ""
	}
	if now.Sub(e.lastMeter) > 2*time.Second {
		return stop("No level meters from the WING", "The app can't see signal levels right now. Check that the Mac's firewall allows this app, then try again.", nil)
	}
	src := sourceName(grp, in)

	if d.peak < -60 { // nothing arriving
		if now.Sub(d.start) < 3*time.Second && len(d.tried) == 0 {
			r.Headline = "Listening. Keep playing."
			return r, ""
		}
		// 1. Wrong source selected: the usual cause here.
		if at("in/set/srcauto").Num != 0 && v["/io/altsw"].Num != 0 {
			return stop("The desk-wide MAIN/ALT switch is on ALT",
				"The whole desk is switched to ALT inputs. That is normally only for playing back a recording. Switching back changes every channel that follows it.",
				&Fix{"altsw", "Switch the whole desk back to MAIN"})
		}
		if at("in/set/srcauto").Num == 0 && at("in/set/altsrc").Num != 0 {
			if g, known := good.num(chAddr(n, "in/set/altsrc")); !known || g == 0 {
				if auto && !d.tried["main"] {
					return r, "main"
				}
				return stop("This channel is listening to its ALT input", "The channel is set to its ALT input instead of MAIN.", &Fix{"main", "Switch it to MAIN"})
			}
		}
		if g, known := good.str(chAddr(n, "in/conn/grp")); known {
			gi, _ := good.num(chAddr(n, "in/conn/in"))
			if !strings.EqualFold(g, grp) || int(gi) != in {
				want := sourceName(g, int(gi))
				// Only the aux mix-up is safe to assume; other changes may be deliberate.
				if strings.EqualFold(grp, "AUX") && auto && !d.tried["patch"] {
					return r, "patch"
				}
				return stop("The input is patched to "+src, "When everything last worked, this channel used "+want+". Now it is set to "+src+".",
					&Fix{"patch", "Put it back to " + want})
			}
		}
		if strings.EqualFold(grp, "OFF") || grp == "" {
			return stop("No input is assigned to this channel", "This channel has no input assigned. On the WING, select the channel, open its input page and pick the socket you plugged into.", nil)
		}
		if strings.EqualFold(grp, "AUX") {
			return stop("The input is patched to "+src, "This channel listens to the AUX inputs, not the stage. On the WING, select the channel, open its input page and pick the stage socket. Then save a known-good setup in Setup so the app can do this for you next time.", nil)
		}
		ok("The channel is set to " + src)
		sa := fmt.Sprintf("/io/in/%s/%d/", grp, in)
		if v[sa+"mute"].Num != 0 {
			return stop("The input itself is muted", "The socket is muted before it reaches the channel.", &Fix{"srcmute", "Unmute the input"})
		}
		// 2. Plugged in somewhere else?
		var also []string
		for i := 1; i <= numCh; i++ {
			if i != n && !d.before[i] && e.ch[i].lastHeard.After(d.start) {
				also = append(also, e.label(i))
			}
		}
		if len(also) > 0 && len(also) <= 3 {
			return stop("Nothing on channel "+fmt.Sprint(n)+", but new signal on "+strings.Join(also, " and "),
				"It looks like you may be plugged into the wrong socket. Signal just appeared on "+strings.Join(also, " and ")+".", nil,
				"Move the cable to "+src+".")
		}
		// 3. Preamp settings.
		if g, seen := v[sa+"g"]; seen {
			if was, known := good.num(sa + "g"); known && g.Num < was-10 {
				return stop(fmt.Sprintf("The gain is at %.1f dB; it was %.1f", g.Num, was), "The input gain has been turned well down since things last worked.", &Fix{"gain", fmt.Sprintf("Set the gain to %.1f dB", was)})
			}
		}
		if was, known := good.num(sa + "vph"); known && was != 0 && v[sa+"vph"].Num == 0 {
			return stop("Phantom power (48V) is off", "This input normally uses 48V phantom power and it is off now.", &Fix{"phantom", "Mute the channel and turn 48V on"})
		}
		// 4. The desk is fine, so it is something you can touch.
		return stop("No signal is reaching the WING", "The WING is set up correctly, so the problem is between the instrument and the socket. Work down this list and keep playing. I'll tell you the moment I hear it.", nil,
			physicalChecks(e.conf(n).Role, src)...)
	}

	ok(fmt.Sprintf("Signal is reaching the WING (%.0f dB)", d.peak))
	if d.peak < -45 {
		if was, known := good.num(fmt.Sprintf("/io/in/%s/%d/g", grp, in)); known && v[fmt.Sprintf("/io/in/%s/%d/g", grp, in)].Num < was-3 {
			return stop("The signal is very quiet", "The signal is there but very quiet, and the gain is lower than usual.", &Fix{"gain", fmt.Sprintf("Set the gain to %.1f dB", was)})
		}
		return stop("The signal is very quiet", "The signal is there but very quiet.", nil,
			"Turn the instrument or pedal volume up.", "Then bring the gain up on the WING until the loudest playing reads about -18 dB.")
	}
	ok("The level is healthy")
	if at("mute").Num != 0 {
		return stop("The channel is muted", "Sound is arriving, but the channel is muted.", &Fix{"unmute", "Unmute it"})
	}
	for _, g := range groups {
		x := v[g]
		if strings.HasSuffix(g, "mute") && x.Num != 0 {
			what := "DCA"
			if strings.HasPrefix(g, "/mgrp") {
				what = "mute group"
			}
			num := strings.Split(g, "/")[2]
			return stop(what+" "+num+" is muted", "This channel belongs to "+what+" "+num+", which is muted. Unmute it on the WING when the stage is ready, since it affects other channels too.", nil)
		}
		if strings.HasSuffix(g, "fdr") && x.Num < -50 {
			num := strings.Split(g, "/")[2]
			return stop("DCA "+num+" is down", "This channel belongs to DCA "+num+", and its fader is all the way down. Bring it up on the WING.", nil)
		}
	}
	ok("The channel is not muted")
	if at("gate/on").Num != 0 && c.gateG < -20 {
		return stop("The gate is closed", "The noise gate is holding the sound back. Turn the gate off on the WING, or lower its threshold.", &Fix{"gate", "Turn the gate off"})
	}
	if at("fdr").Num < -40 {
		target := -15.0
		if was, known := good.num(chAddr(n, "fdr")); known && was > -40 {
			target = min(was, 0)
		}
		return stop("The fader is down", "Sound is arriving, but the fader is down.", &Fix{"fader", fmt.Sprintf("Fade it up to %.0f dB", target)})
	}
	ok("The fader is up")
	if on, seen := v[chAddr(n, "main/1/on")]; seen && (on.Num == 0 || at("main/1/lvl").Num < -40) {
		if was, known := good.num(chAddr(n, "main/1/on")); known && was != 0 {
			return stop("It is not sent to the main speakers", "The channel is not being sent to the main mix.", &Fix{"mainon", "Send it to the main speakers"})
		}
		return stop("It is not sent straight to the main speakers", "This channel does not go straight to the main mix. If it normally goes through a group bus, check that bus. If not, turn on its MAIN 1 send on the WING.", nil)
	}
	if v["/main/1/mute"].Num != 0 {
		return stop("The main speakers are muted", "The main output is muted on the WING. Unmute it when the room is ready.", nil)
	}
	if m, seen := v["/main/1/fdr"]; seen && m.Num < -40 {
		return stop("The main fader is down", "The main fader is down. Bring it up slowly on the WING.", nil)
	}
	ok("It is going to the main speakers")
	r.Solved = true
	r.Headline = "Channel " + fmt.Sprint(n) + " is working. If you still can't hear it, check that the speakers and amps are on."
	return r, ""
}

func physicalChecks(role, src string) []string {
	last := "Try a cable you know works, then a different socket."
	plug := "Check the cable is pushed all the way in at both ends, and that it goes to " + src + "."
	switch {
	case isVoice(role):
		return []string{"Check the mic's switch is on. If it is wireless, check for a fresh battery, and that the receiver shows signal.", plug, last}
	case role == "guitar" || role == "bass":
		return []string{"Turn the volume knob on the instrument all the way up.",
			"Step on the tuner pedal once. A tuner that is on silences everything.",
			"Plug straight into the DI box, skipping the pedals. If that works, it is a pedal or its power.",
			"If the DI box is an active one, it needs a battery or 48V.", plug, last}
	case role == "keys":
		return []string{"Turn the keyboard's master volume up.", "Use the keyboard's main output (the one marked L/MONO), not the headphone jack.", plug, last}
	}
	return []string{"Make sure the instrument or mic is switched on and turned up.", plug, last}
}

// ApplyFix carries out one fix the report offered.
func (e *Engine) ApplyFix(n int, id string) error {
	e.mu.Lock()
	w, good, d := e.wing, e.set.KnownGood, e.docs[n]
	e.mu.Unlock()
	if w == nil || d == nil {
		return fmt.Errorf("start the soundcheck helper on this channel first")
	}
	gv, err := w.Get(chAddr(n, "in/conn/grp"))
	if err != nil {
		return err
	}
	iv, err := w.Get(chAddr(n, "in/conn/in"))
	if err != nil {
		return err
	}
	src := fmt.Sprintf("/io/in/%s/%d/", gv.Str, int(iv.Num))
	did := ""
	switch id {
	case "main":
		err, did = w.Set(chAddr(n, "in/set/altsrc"), 0), "Switched the channel from ALT to MAIN"
	case "altsw":
		err, did = w.Set("/io/altsw", 0), "Switched the whole desk back to MAIN inputs"
	case "patch":
		g, ok1 := good.str(chAddr(n, "in/conn/grp"))
		i, ok2 := good.num(chAddr(n, "in/conn/in"))
		if !ok1 || !ok2 {
			return fmt.Errorf("there is no known-good setup saved for this channel")
		}
		if err = w.Set(chAddr(n, "in/conn/grp"), g); err == nil {
			err = w.Set(chAddr(n, "in/conn/in"), int(i))
		}
		did = "Put the input back to " + sourceName(g, int(i))
	case "srcmute":
		err, did = w.Set(src+"mute", 0), "Unmuted the input"
	case "gain":
		g, ok := good.num(src + "g")
		if !ok {
			return fmt.Errorf("there is no known-good gain saved for this input")
		}
		err, did = w.Set(src+"g", g), fmt.Sprintf("Set the gain to %.1f dB", g)
	case "phantom": // 48V makes a loud pop, so never switch it on through an open channel
		if err = w.Set(chAddr(n, "mute"), 1); err == nil {
			time.Sleep(150 * time.Millisecond)
			err = w.Set(src+"vph", 1)
		}
		did = "Muted the channel and turned on 48V. Unmute it after a few seconds"
	case "unmute":
		err, did = w.Set(chAddr(n, "mute"), 0), "Unmuted the channel"
	case "gate":
		err, did = w.Set(chAddr(n, "gate/on"), 0), "Turned the gate off"
	case "mainon":
		if lvl, ok := good.num(chAddr(n, "main/1/lvl")); ok {
			err = w.Set(chAddr(n, "main/1/lvl"), lvl)
		}
		if err == nil {
			err = w.Set(chAddr(n, "main/1/on"), 1)
		}
		did = "Turned on the send to the main speakers"
	case "fader":
		target := -15.0
		if was, ok := good.num(chAddr(n, "fdr")); ok && was > -40 {
			target = min(was, 0)
		}
		for db := -40.0; db < target; db += 1.5 { // about three seconds, never a jump
			w.Send(chAddr(n, "fdr"), db)
			time.Sleep(100 * time.Millisecond)
		}
		err, did = w.Set(chAddr(n, "fdr"), math.Round(target*10)/10), fmt.Sprintf("Faded the channel up to %.0f dB", target)
	default:
		return fmt.Errorf("unknown fix")
	}
	if err != nil {
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	d.did = append(d.did, did)
	d.peak, d.peakAt = silence, time.Now()
	e.addLog(did + " on " + e.label(n))
	return nil
}

// SaveKnownGood remembers the routing and levels of a working desk.
func (e *Engine) SaveKnownGood() (int, error) {
	e.mu.Lock()
	w := e.wing
	e.mu.Unlock()
	if w == nil {
		return 0, fmt.Errorf("connect to the WING first")
	}
	var ask []string
	for n := 1; n <= numCh; n++ {
		ask = append(ask, doctorAddrs(n)...)
	}
	got := w.GetMany(ask)
	if len(got) < numCh*8 {
		return 0, fmt.Errorf("the WING only answered some of the questions, so nothing was saved. Try again")
	}
	src := map[string]bool{}
	for n := 1; n <= numCh; n++ {
		if g := got[chAddr(n, "in/conn/grp")].Str; hasPreamp(g) {
			p := fmt.Sprintf("/io/in/%s/%d/", g, int(got[chAddr(n, "in/conn/in")].Num))
			src[p+"g"], src[p+"vph"] = true, true
		}
	}
	ask = ask[:0]
	for a := range src {
		ask = append(ask, a)
	}
	for a, x := range w.GetMany(ask) {
		got[a] = x
	}
	s := &Snapshot{Taken: time.Now(), Str: map[string]string{}, Num: map[string]float64{}}
	for a, x := range got {
		if strings.HasSuffix(a, "/grp") || strings.HasSuffix(a, "/altgrp") || strings.HasSuffix(a, "/tags") {
			s.Str[a] = x.Str
		} else {
			s.Num[a] = x.Num
		}
	}
	e.mu.Lock()
	e.set.KnownGood = s
	e.addLog("Saved this setup as known good")
	e.mu.Unlock()
	e.save()
	return len(got), nil
}
