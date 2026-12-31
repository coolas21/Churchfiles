package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

// Settings are everything remembered between runs.
type Settings struct {
	WingIP      string             `json:"wingIP"`
	MetersOK    bool               `json:"metersOK"`   // someone confirmed the right channel moves
	EarsChosen  bool               `json:"earsChosen"` // someone said which buses are in-ears
	EarBuses    []int              `json:"earBuses"`   // buses that feed in-ear mixes
	AutoFix     bool               `json:"autoFix"`    // soundcheck may switch ALT back to MAIN itself
	VocalUp     float64            `json:"vocalUp"`    // most a vocal may be raised, dB
	VocalDown   float64            `json:"vocalDown"`  // most a vocal may be lowered, dB
	BandRange   float64            `json:"bandRange"`  // most an instrument may move by levelling, dB
	BandDuck    float64            `json:"bandDuck"`   // most the band may drop under the lead vocal, dB
	Strength    float64            `json:"strength"`   // 0..1, how much of a level change is corrected
	FaderCeil   float64            `json:"faderCeil"`  // no ride goes above this fader position, dB
	Channels    map[int]*ChSetting `json:"channels"`
	Margin      float64            `json:"margin"` // learned lead-vocal level over the band, dB
	MarginKnown bool               `json:"marginKnown"`
	KnownGood   *Snapshot          `json:"knownGood"`
}

type ChSetting struct {
	Role   string  `json:"role"`
	Ride   bool    `json:"ride"`
	Ref    float64 `json:"ref"` // learned normal input level while playing, dB
	HasRef bool    `json:"hasRef"`
}

// Snapshot is the console's routing at a time when everything worked.
type Snapshot struct {
	Taken time.Time          `json:"taken"`
	Str   map[string]string  `json:"str"`
	Num   map[string]float64 `json:"num"`
}

func (s *Snapshot) num(a string) (float64, bool) {
	if s == nil {
		return 0, false
	}
	v, ok := s.Num[a]
	return v, ok
}

func (s *Snapshot) str(a string) (string, bool) {
	if s == nil {
		return "", false
	}
	v, ok := s.Str[a]
	return v, ok
}

func defaultSettings() Settings {
	return Settings{AutoFix: true, VocalUp: 3, VocalDown: 6, BandRange: 2, BandDuck: 3,
		Strength: 0.6, FaderCeil: 5, Channels: map[int]*ChSetting{}}
}

func clamp(x, lo, hi float64) float64 { return max(lo, min(hi, x)) }

// sane keeps hand-edited or out-of-range settings inside safe limits.
func (s *Settings) sane() {
	s.VocalUp = clamp(s.VocalUp, 0, 6)
	s.VocalDown = clamp(s.VocalDown, 0, 12)
	s.BandRange = clamp(s.BandRange, 0, 4)
	s.BandDuck = clamp(s.BandDuck, 0, 6)
	s.Strength = clamp(s.Strength, 0, 1)
	s.FaderCeil = clamp(s.FaderCeil, -10, 10)
	if s.Channels == nil {
		s.Channels = map[int]*ChSetting{}
	}
}

type Store struct{ dir string }

func (st Store) path() string { return filepath.Join(st.dir, "settings.json") }

func (st Store) load() Settings {
	s := defaultSettings()
	if b, err := os.ReadFile(st.path()); err == nil {
		if json.Unmarshal(b, &s) != nil {
			os.Rename(st.path(), st.path()+".unreadable")
			s = defaultSettings()
		}
	}
	s.sane()
	return s
}

func (st Store) save(s Settings) error {
	if err := os.MkdirAll(st.dir, 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	tmp := st.path() + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, st.path())
}
