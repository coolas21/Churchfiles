package main

import (
	"encoding/binary"
	"errors"
	"math"
	"strings"
)

// Minimal OSC encode/decode: strings, int32 and float32 are all the WING uses.

func oscPad(s string) []byte {
	b := append([]byte(s), 0)
	for len(b)%4 != 0 {
		b = append(b, 0)
	}
	return b
}

func oscEncode(addr string, args ...any) []byte {
	out := oscPad(addr)
	if len(args) == 0 {
		return out // the WING treats a bare address as "get"
	}
	tags := ","
	var body []byte
	for _, a := range args {
		switch v := a.(type) {
		case int:
			tags += "i"
			body = binary.BigEndian.AppendUint32(body, uint32(int32(v)))
		case float64:
			tags += "f"
			body = binary.BigEndian.AppendUint32(body, math.Float32bits(float32(v)))
		case string:
			tags += "s"
			body = append(body, oscPad(v)...)
		}
	}
	return append(append(out, oscPad(tags)...), body...)
}

var errOSC = errors.New("bad OSC packet")

func oscString(b []byte) (string, []byte, error) {
	i := strings.IndexByte(string(b), 0)
	if i < 0 {
		return "", nil, errOSC
	}
	n := (i/4 + 1) * 4
	if n > len(b) {
		return "", nil, errOSC
	}
	return string(b[:i]), b[n:], nil
}

func oscDecode(b []byte) (string, []any, error) {
	addr, rest, err := oscString(b)
	if err != nil {
		return "", nil, err
	}
	if len(rest) == 0 {
		return addr, nil, nil
	}
	tags, rest, err := oscString(rest)
	if err != nil || !strings.HasPrefix(tags, ",") {
		return "", nil, errOSC
	}
	var args []any
	for _, t := range tags[1:] {
		switch t {
		case 's':
			var s string
			if s, rest, err = oscString(rest); err != nil {
				return "", nil, err
			}
			args = append(args, s)
		case 'i', 'f':
			if len(rest) < 4 {
				return "", nil, errOSC
			}
			u := binary.BigEndian.Uint32(rest)
			rest = rest[4:]
			if t == 'i' {
				args = append(args, int(int32(u)))
			} else {
				args = append(args, float64(math.Float32frombits(u)))
			}
		default:
			return "", nil, errOSC
		}
	}
	return addr, args, nil
}
