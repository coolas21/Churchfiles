package main

import (
	"encoding/binary"
	"fmt"
	"math"
	"net"
	"strings"
	"sync"
	"time"
)

const (
	numCh       = 40
	wordsPerCh  = 8 // input L/R, output L/R, gate key, gate gain, dyn key, dyn gain
	silence     = -128.0
	meterReport = 1
)

// Value is the last thing the console told us about one parameter.
type Value struct {
	Str string
	Num float64
	At  time.Time
}

// Wing talks to the console: OSC on UDP 2223 for parameters, and the native
// protocol on TCP 2222 for subscribing to level meters (which arrive by UDP).
type Wing struct {
	oscConn  *net.UDPConn
	mtrConn  *net.UDPConn
	host     string
	natPort  int
	done     chan struct{}
	once     sync.Once
	onMeters func([][wordsPerCh]float64)

	mu     sync.Mutex
	cache  map[string]Value
	wait   map[string][]chan Value
	lastRx time.Time
}

func dialWing(host string, oscPort, natPort int, onMeters func([][wordsPerCh]float64)) (*Wing, error) {
	ra, err := net.ResolveUDPAddr("udp4", net.JoinHostPort(host, fmt.Sprint(oscPort)))
	if err != nil {
		return nil, err
	}
	oc, err := net.DialUDP("udp4", nil, ra)
	if err != nil {
		return nil, err
	}
	mc, err := meterSocket()
	if err != nil {
		oc.Close()
		return nil, err
	}
	w := &Wing{oscConn: oc, mtrConn: mc, host: host, natPort: natPort, onMeters: onMeters,
		done: make(chan struct{}), cache: map[string]Value{}, wait: map[string][]chan Value{}}
	go w.readOSC()
	if _, err := w.Get("/ch/1/fdr"); err != nil {
		w.Close()
		return nil, fmt.Errorf("no answer from a WING at %s", host)
	}
	go w.readMeters()
	go w.subscribeMeters()
	return w, nil
}

// meterSocket avoids ports containing the byte 0xDF, which is the native
// protocol's escape byte, so the request never needs escaping.
func meterSocket() (*net.UDPConn, error) {
	var held []*net.UDPConn
	defer func() {
		for _, c := range held {
			c.Close()
		}
	}()
	for i := 0; i < 600; i++ {
		c, err := net.ListenUDP("udp4", &net.UDPAddr{})
		if err != nil {
			return nil, err
		}
		p := c.LocalAddr().(*net.UDPAddr).Port
		if p>>8 != 0xDF && p&0xFF != 0xDF {
			return c, nil
		}
		held = append(held, c)
	}
	return nil, fmt.Errorf("no usable network port for meters")
}

func (w *Wing) Close() {
	w.once.Do(func() { close(w.done); w.oscConn.Close(); w.mtrConn.Close() })
}

func (w *Wing) closed() bool {
	select {
	case <-w.done:
		return true
	default:
		return false
	}
}

func (w *Wing) readOSC() {
	buf := make([]byte, 65536)
	for {
		n, err := w.oscConn.Read(buf)
		if w.closed() {
			return
		}
		if err != nil { // e.g. "connection refused" while the console reboots
			time.Sleep(20 * time.Millisecond)
			continue
		}
		addr, args, err := oscDecode(buf[:n])
		if err != nil || len(args) == 0 {
			continue
		}
		// Numbers come back as (text, 0..1 position, real value); enums as text.
		v := Value{At: time.Now()}
		if s, ok := args[0].(string); ok {
			v.Str = s
		}
		switch x := args[len(args)-1].(type) {
		case float64:
			v.Num = x
		case int:
			v.Num = float64(x)
		}
		w.mu.Lock()
		w.lastRx = v.At
		w.cache[addr] = v
		chans := w.wait[addr]
		delete(w.wait, addr)
		w.mu.Unlock()
		for _, c := range chans {
			c <- v
		}
	}
}

// Ask requests a value without waiting; the answer lands in the cache.
func (w *Wing) Ask(addr string) { w.oscConn.Write(oscEncode(addr)) }

func (w *Wing) Cached(addr string) (Value, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	v, ok := w.cache[addr]
	return v, ok
}

func (w *Wing) Alive() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return time.Since(w.lastRx) < 3*time.Second
}

func (w *Wing) Get(addr string) (Value, error) {
	for try := 0; try < 3; try++ {
		c := make(chan Value, 1)
		w.mu.Lock()
		w.wait[addr] = append(w.wait[addr], c)
		w.mu.Unlock()
		w.Ask(addr)
		select {
		case v := <-c:
			return v, nil
		case <-w.done:
			return Value{}, fmt.Errorf("disconnected")
		case <-time.After(300 * time.Millisecond):
		}
	}
	return Value{}, fmt.Errorf("the WING did not answer for %s", addr)
}

// GetMany fetches a batch, with only a few questions in flight at once so the
// console is not flooded. Unanswered addresses are missing from the result.
func (w *Wing) GetMany(addrs []string) map[string]Value {
	out := map[string]Value{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)
	for _, a := range addrs {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer func() { <-sem; wg.Done() }()
			if v, err := w.Get(a); err == nil {
				mu.Lock()
				out[a] = v
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	return out
}

// Send writes a value without checking it (used for fast fader rides, which
// are checked by the regular fader polling instead).
func (w *Wing) Send(addr string, val any) { w.oscConn.Write(oscEncode(addr, val)) }

// Set writes a value and reads it back, because a remote-locked WING accepts
// writes and silently ignores them.
func (w *Wing) Set(addr string, val any) error {
	var got Value
	for try := 0; try < 3; try++ {
		w.Send(addr, val)
		time.Sleep(40 * time.Millisecond)
		v, err := w.Get(addr)
		if err != nil {
			return err
		}
		got = v
		if sameValue(val, v) {
			return nil
		}
	}
	return fmt.Errorf("the WING did not accept the change to %s (it still reads %s). Check that Remote Lock is off", addr, got.Str)
}

func sameValue(want any, got Value) bool {
	switch x := want.(type) {
	case string:
		return strings.EqualFold(x, got.Str)
	case int:
		return int(math.Round(got.Num)) == x
	case float64:
		// The console rounds to its own steps: allow 0.3 or 3 percent.
		return math.Abs(got.Num-x) <= math.Max(0.3, math.Abs(x)*0.03)
	}
	return false
}

func meterRequest(port, base int) []byte {
	b := []byte{0xDF, 0xD3, 0xD3, byte(port >> 8), byte(port), 0xD4, 0, 0, 0, meterReport, 0xDC}
	for i := 0; i < numCh; i++ {
		b = append(b, 0xA0, byte(i+base))
	}
	return append(b, 0xDE, 0xDF, 0xD1)
}

var meterRenew = []byte{0xDF, 0xD3, 0xD4, 0, 0, 0, meterReport, 0xDF, 0xD1}

func (w *Wing) subscribeMeters() {
	port := w.mtrConn.LocalAddr().(*net.UDPAddr).Port
	for !w.closed() {
		c, err := net.DialTimeout("tcp4", net.JoinHostPort(w.host, fmt.Sprint(w.natPort)), 2*time.Second)
		if err == nil {
			go func() { // the console also streams parameter changes here; discard them
				b := make([]byte, 4096)
				for {
					if _, err := c.Read(b); err != nil {
						return
					}
				}
			}()
			_, err = c.Write(append([]byte{0xDF, 0xD1}, meterRequest(port, 0)...))
			for err == nil {
				select {
				case <-w.done:
					c.Close()
					return
				case <-time.After(2 * time.Second): // reports stop 5 s after the last renewal
					c.SetWriteDeadline(time.Now().Add(2 * time.Second))
					_, err = c.Write(meterRenew)
				}
			}
			c.Close()
		}
		select {
		case <-w.done:
		case <-time.After(time.Second):
		}
	}
}

func decodeMeters(b []byte) ([][wordsPerCh]float64, bool) {
	if len(b) != 4+numCh*wordsPerCh*2 || binary.BigEndian.Uint32(b) != meterReport {
		return nil, false
	}
	out := make([][wordsPerCh]float64, numCh)
	for c := range out {
		for i := range out[c] {
			o := 4 + (c*wordsPerCh+i)*2
			out[c][i] = float64(int16(binary.BigEndian.Uint16(b[o:]))) / 256
		}
	}
	return out, true
}

func (w *Wing) readMeters() {
	buf := make([]byte, 4096)
	host := net.ParseIP(w.host)
	for {
		n, from, err := w.mtrConn.ReadFromUDP(buf)
		if w.closed() {
			return
		}
		if err != nil {
			time.Sleep(20 * time.Millisecond)
			continue
		}
		if host != nil && !from.IP.Equal(host) {
			continue
		}
		if m, ok := decodeMeters(buf[:n]); ok {
			w.onMeters(m)
		}
	}
}

type Found struct{ IP, Name, Model, Firmware string }

// discover broadcasts "WING?" on every network the Mac is on.
func discover() []Found {
	c, err := net.ListenUDP("udp4", &net.UDPAddr{})
	if err != nil {
		return nil
	}
	defer c.Close()
	ifs, _ := net.Interfaces()
	for _, i := range ifs {
		if i.Flags&net.FlagUp == 0 || i.Flags&net.FlagBroadcast == 0 {
			continue
		}
		addrs, _ := i.Addrs()
		for _, a := range addrs {
			n, ok := a.(*net.IPNet)
			if !ok || n.IP.To4() == nil {
				continue
			}
			ip, m := n.IP.To4(), net.IP(n.Mask).To4()
			bc := net.IPv4(ip[0]|^m[0], ip[1]|^m[1], ip[2]|^m[2], ip[3]|^m[3])
			c.WriteToUDP([]byte("WING?"), &net.UDPAddr{IP: bc, Port: 2222})
		}
	}
	out := []Found{}
	seen := map[string]bool{}
	buf := make([]byte, 1024)
	c.SetReadDeadline(time.Now().Add(1500 * time.Millisecond))
	for {
		n, from, err := c.ReadFromUDP(buf)
		if err != nil {
			return out
		}
		f := strings.Split(strings.TrimRight(string(buf[:n]), "\x00"), ",")
		if f[0] != "WING" || seen[from.IP.String()] {
			continue
		}
		seen[from.IP.String()] = true
		for len(f) < 6 {
			f = append(f, "")
		}
		out = append(out, Found{from.IP.String(), f[2], f[3], f[5]})
	}
}
