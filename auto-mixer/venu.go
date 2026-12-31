package main

import (
	"fmt"
	"net"
	"strings"
	"time"
)

// venuCheck only looks. It logs in to a dbx DriveRack VENU360 and asks what
// settings it offers, and changes nothing: dbx has not published the
// addresses of the EQ settings, so the report is what we need to add direct
// control later.
func venuCheck(host, port, password string) (bool, string) {
	if password == "" {
		password = "administrator" // the factory default
	}
	if strings.ContainsAny(password, "\"\r\n") {
		return false, "That password has characters the DriveRack can't accept."
	}
	c, err := net.DialTimeout("tcp4", net.JoinHostPort(host, port), 3*time.Second)
	if err != nil {
		return false, "Nothing answered at " + host + ". Check the address on the VENU360's Utility menu, and that the Mac is on the same network."
	}
	defer c.Close()
	var log strings.Builder
	ask := func(show, cmd string) string {
		c.SetDeadline(time.Now().Add(1500 * time.Millisecond))
		fmt.Fprintf(c, "%s\n", cmd)
		var out []byte
		b := make([]byte, 8192)
		for len(out) < 1<<18 {
			n, err := c.Read(b)
			out = append(out, b[:n]...)
			if err != nil {
				break
			}
			c.SetReadDeadline(time.Now().Add(400 * time.Millisecond))
		}
		fmt.Fprintf(&log, "> %s\n%s\n", show, strings.TrimSpace(strings.ReplaceAll(string(out), password, "[password]")))
		return string(out)
	}
	ask("(hello)", "")
	in := ask("(log in)", `connect administrator "`+password+`"`)
	if !strings.Contains(strings.ToLower(in), "logged in") {
		return false, "The VENU360 answered, but the log-in did not work. Check the password.\n\n" + log.String()
	}
	top := ask("list preset", `ls "\\Preset"`)
	k := 0
	for _, l := range strings.Split(top, "\n") {
		name := strings.TrimSpace(strings.Split(l, ":")[0])
		low := strings.ToLower(name)
		if k < 16 && !strings.ContainsAny(name, "\" \\") && (strings.Contains(low, "eq") || strings.Contains(low, "rta")) {
			ask("list "+name, `ls "\\Preset\`+name+`\SV"`)
			k++
		}
	}
	return true, log.String()
}
