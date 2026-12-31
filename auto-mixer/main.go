// WING Auto-Mixer: rides vocals and band on a Behringer WING, walks
// volunteers through "no sound" problems, and helps with EQ.
package main

import (
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"
)

const listen = "127.0.0.1:8377"

func openBrowser(url string) {
	if runtime.GOOS == "darwin" {
		exec.Command("open", url).Start()
	}
}

func main() {
	practice := flag.Bool("practice", false, "start with the pretend WING")
	noOpen := flag.Bool("no-open", false, "do not open the browser")
	dir := flag.String("data", "", "folder for settings")
	flag.Parse()
	url := "http://" + listen + "/"

	ln, err := net.Listen("tcp4", listen)
	if err != nil { // already running: just show it
		c := http.Client{Timeout: 2 * time.Second}
		if r, e2 := c.Get(url + "api/hello"); e2 == nil {
			b, _ := io.ReadAll(io.LimitReader(r.Body, 64))
			r.Body.Close()
			if string(b) == "wing-auto-mixer" {
				openBrowser(url)
				return
			}
		}
		log.Fatal(err)
	}
	if *dir == "" {
		c, err := os.UserConfigDir()
		if err != nil {
			log.Fatal(err)
		}
		*dir = filepath.Join(c, "WingAutoMixer")
	}
	real := Store{*dir}
	e := newEngine(real)
	var sim *Sim
	startPractice := func() error {
		if sim == nil {
			var err error
			if sim, err = startSim(); err != nil {
				return err
			}
		}
		e.useStore(Store{filepath.Join(*dir, "practice")}, true)
		o, n := sim.Ports()
		return e.Connect("127.0.0.1", o, n)
	}
	if *practice {
		if err := startPractice(); err != nil {
			log.Fatal(err)
		}
	} else if ip := e.set.WingIP; ip != "" {
		go func() {
			if err := e.Connect(ip, 2223, 2222); err != nil {
				e.mu.Lock()
				e.note = "Could not reach the WING at " + ip + ". Open Setup to connect."
				e.mu.Unlock()
			}
		}()
	}
	fmt.Println("WING Auto-Mixer is running at", url)
	if !*noOpen {
		openBrowser(url)
	}
	log.Fatal(http.Serve(ln, e.handler(real, startPractice, func() { os.Exit(0) })))
}
