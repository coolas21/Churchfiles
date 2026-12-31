# WING Auto-Mixer

A Mac app that helps mix on a Behringer WING. It runs on the Mac, opens in the browser, and talks to the WING over the network. Nothing goes to the internet, except that the Speak button uses the browser's own speech service.

**It has only been tested against a pretend WING so far.** Try it at a rehearsal before a service.

## What it does

- **Mix.** Rides vocals up and down to hold the level they had when you taught it, and eases the band down when it covers the lead vocal.
- **Soundcheck.** Type "I plugged the guitar in on channel 5 but there's no sound". It follows the signal from the socket to the main speakers, says what is wrong, and offers a one-press fix. It switches a silent channel from ALT back to MAIN by itself. It also undoes an AUX mix-up by itself once you have saved a known-good setup.
- **EQ.** Say how a channel sounds ("muddy", "harsh"), or solo it and let the app listen. You see the change before it is applied, and you can undo it.
- **Speakers.** Plays test noise, measures several seats with the RTA mic, and gives EQ settings to enter on the VENU360.

## Install

1. Unzip `WING-Auto-Mixer.zip` and move the app to Applications.
2. Open it. macOS will block it because it isn't from the App Store. Go to System Settings, Privacy & Security, scroll down and press **Open Anyway**. You only do this once.
3. If macOS asks about finding devices on the local network, press **Allow**. Without it the app can't reach the WING. If the firewall asks about incoming connections, allow that too, because the level meters arrive that way.

The app has no window of its own. Open it again to bring its page back. Quit it from the bottom of Setup.

## First time at the desk

1. In **Setup**, press **Find it for me**, then **Connect**. The WING's Remote Lock must be off.
2. Talk into one mic. Tick **The right channel moved** only if the app names the right channel.
3. Tick every bus that feeds in-ears, and press **Save**. Channels that feed those buses after the fader are never ridden.
4. Check the role of each channel. Roles are guessed from the names on the WING.
5. With everything working, press **Save today's setup as known good**.
6. In **Mix**, get the band sounding right by hand, then press **Learn this mix** while they play a full song section.
7. Watch the **Ride** column for a song. It shows what the app would do without moving anything.
8. Press **Start auto-mix**.

## Limits it keeps

- Vocals: up 3 dB, down 6 dB. Instruments: up or down 2 dB, plus 3 dB down under the vocal. You can change these in Setup.
- Touch a fader and your position wins. The app leaves that channel alone for 6 seconds, then works from where you left it.
- It never unmutes anything while mixing, and never raises a mic nobody is using.
- If the meters stop, faders hold still. If the WING goes missing, the auto-mix stops.
- **Stop and put faders back** returns every fader to where you had it.

It rides from each channel's input level, so it doesn't notice changes you make to gain or compression. After changing a channel's gain, learn the mix again.

## Audio input

The mixing works from the WING's own level meters and needs no audio. A mic is only for three extras:

- **Ringing alert:** a mic in the room. Boosts pause when it hears feedback starting.
- **Listening EQ:** send the WING's solo or monitor signal to the first pair of its USB outputs, plug the WING into the Mac by USB, and pick it in Setup.
- **Speaker tuning:** the RTA mic needs 48V, so plug it into an audio interface, or into a spare WING channel sent to USB. Keep that channel out of the main mix. If it is plugged into the VENU360, the Mac can't hear it.

## VENU360

dbx doesn't publish how to change the VENU360's EQ over the network, so the app doesn't try. **Speakers, VENU360 connection check** logs in, looks at what the unit offers, and changes nothing. That report is what's needed to add direct control.

## For developers

Go, no dependencies. `go run . -practice` starts it with a pretend WING; `go test ./...` runs the tests; `./build-mac.sh` builds the app on a Mac.

Protocol sources: [WING Remote Protocols](https://cdn-media.empowertribe.com/f255e02a7d164692b3ac2aff862cfcad/WING%20Remote%20Protocols%20FW%203.0.6.pdf) (OSC), [libwing](https://github.com/dannydulai/libwing) and [Behringer-Wing-Emulator](https://github.com/janikwitzig/Behringer-Wing-Emulator) (meters), [dbx-venu360](https://github.com/fiLLLip/dbx-venu360) (log-in). Meter channel numbers start at 0 going by libwing's example; the meter check in Setup exists to confirm that on a real desk.
