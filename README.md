# ps5cast

Show your PS5's video feed in a window on your PC (Windows, macOS or Linux), ready to share on Discord, or stream it from OBS with your microphone and webcam in sync with the game ([streamer mode](#streamer-mode-obs)).
No capture card, no Remote Play, no router setup.

## How it works

The PS5 believes it is broadcasting to Twitch:
1. you set the PC's IP as the PS5's **primary DNS**;
2. ps5cast answers the DNS queries: Twitch ingest domains point to the PC, everything else is relayed to 1.1.1.1.
   The ingest domains are the built-in ones plus the list Twitch publishes, read at startup;
3. the PS5 sends its RTMP stream (1080p60 H.264) to the PC on port 1935;
4. ps5cast serves it, without re-encoding, to:
   - **mpv**, if installed (a "PS5" window): the recommended way. It has the lowest latency and decodes on the GPU when it can, which keeps the picture in sync with the sound while Discord captures the window. When the window falls behind (busy PC, window being moved), it comes back to the live picture on its own: mpv plays slightly faster for a few seconds, and past about a second of delay the picture skips ahead. ffplay is used when mpv is missing;
   - **the built-in web page** `http://localhost:8080` (Chrome/Edge, about 200 ms of buffer, nothing to install);
   - **OBS** through `http://<pc-ip>:8080/stream.flv`: a second behind, but never cut, so the latency stays the same all along (see [streamer mode](#streamer-mode-obs));
   - **VLC** (or anything that wants the live picture) through `http://<pc-ip>:8080/live.flv`.

Nothing is sent to Twitch. The stream key is never displayed or stored.

## Download

Pick the file for your system from the [latest release](https://github.com/AlanSnt/ps5-cast/releases/latest):

| System | File |
|---|---|
| Windows | [`ps5cast-windows-amd64.exe`](https://github.com/AlanSnt/ps5-cast/releases/latest/download/ps5cast-windows-amd64.exe) |
| macOS Apple Silicon (M1 and later) | [`ps5cast-darwin-arm64.tar.gz`](https://github.com/AlanSnt/ps5-cast/releases/latest/download/ps5cast-darwin-arm64.tar.gz) |
| macOS Intel | [`ps5cast-darwin-amd64.tar.gz`](https://github.com/AlanSnt/ps5-cast/releases/latest/download/ps5cast-darwin-amd64.tar.gz) |
| Linux x86-64 | [`ps5cast-linux-amd64.tar.gz`](https://github.com/AlanSnt/ps5-cast/releases/latest/download/ps5cast-linux-amd64.tar.gz) |

Requires Windows 10, macOS 13 or a 64-bit Linux, or later. The binaries are not signed: Windows and macOS show a warning on first launch.

At startup, a released binary asks GitHub for the latest stable release and prints a link in the console when a newer one exists. It downloads nothing by itself.

## Setup

1. *(Recommended)* Install mpv, the best way to watch and share the stream: `winget install shinchiro.mpv` (Windows), `brew install mpv` (macOS) or your distribution's `mpv` package (Linux). You can also drop the mpv binary next to ps5cast. Without mpv, the web page opens on its own.
2. Start ps5cast:
   - **Windows**: double-click `ps5cast-windows-amd64.exe`. If SmartScreen blocks it: More info → Run anyway. When Windows asks, allow access on **private networks**.
   - **macOS**: in a terminal, from the download folder:
     ```sh
     tar -xzf ps5cast-darwin-arm64.tar.gz    # skip if Safari already extracted the archive
     xattr -d com.apple.quarantine ps5cast   # lifts the Gatekeeper block
     ./ps5cast
     ```
     On an Intel Mac, replace `arm64` with `amd64`. If the macOS firewall asks, allow incoming connections.
   - **Linux**: port 53 is reserved for root, so grant the binary that right once:
     ```sh
     tar -xzf ps5cast-linux-amd64.tar.gz
     sudo setcap cap_net_bind_service=+ep ./ps5cast
     ./ps5cast
     ```
3. On the PS5, link your Twitch account first: Settings → Users and Accounts → Link with Other Services → Twitch. Do it **before** changing the DNS: the account must already be signed in when the PS5 starts using the PC as its DNS.
4. On the PS5: Settings → Network → Settings → Set Up Internet Connection → your connection → Advanced Settings
   - DNS Settings: **Manual**
   - Primary DNS: the IP printed by ps5cast
   - Secondary DNS: `1.1.1.1` (Internet keeps working when the PC is off)
5. Start a Twitch broadcast with the Create button.
6. The mpv window (or the page) shows the game. In Discord: Share Your Screen → the "PS5" window, or the browser window. To stream from OBS instead, see [streamer mode](#streamer-mode-obs).

Web page: click = enable sound (the browser starts muted), **f** fullscreen, **m** mute, **s** latency stats.
Console: **Enter** restarts the mpv window, **c** then Enter starts the [sync calibration](#sync-calibration), **d** then Enter turns the [debug log](#debug-log) on or off, **Ctrl+C** quits.

### VLC
Media → Open Network Stream → `http://<pc-ip>:8080/live.flv`.

## Streamer mode (OBS)

To stream the PS5 from OBS with your own microphone and webcam, both in step with the game.

ps5cast sends the stream two ways:

| | Live (mpv window, web page, `/live.flv`) | Streamer (`/stream.flv`, for OBS) |
|---|---|---|
| Latency | as low as possible | constant: `-stream-buffer` (1 s) after the fastest picture |
| Network hiccup | the late pictures are skipped: the picture jumps, and stays live | nothing is skipped: the buffer absorbs it. After a stall longer than the buffer, the late pictures go out at once, then the stream is back on its usual delay |
| Made for | playing on the PC, sharing on Discord | a clean stream, whose delay OBS can match |

Your voice reaches OBS at once, the game a moment later: it went through the PS5's encoder, the network and that buffer. Because the streamer delay never moves, ps5cast can delay your microphone and webcam by exactly as much.

### Quick start
1. OBS 30 or later: Tools → **WebSocket Server Settings** → check **Enable WebSocket server**.
2. Start ps5cast on the same PC, and a broadcast on the PS5. The console says "OBS connected", and a **"PS5 (ps5cast)"** source appears in the current scene.
3. Once: [calibrate](#sync-calibration) (3 claps).

ps5cast then keeps your microphones and webcams in sync with the PS5, and puts them back as they were when it quits.

### Connection to OBS
ps5cast connects to OBS through its WebSocket server:
- **OBS on the same PC** (`-obs auto`, the default): ps5cast reads the port and the password from OBS's own settings. Started before OBS, it connects once OBS is there, and again after OBS restarts.
- **OBS on another PC**: start ps5cast with `-obs <obs-pc-ip>:4455` and put the password shown in OBS (Show Connect Info) in the `PS5CAST_OBS_PASSWORD` environment variable. Do the same with OBS 28 or 29, which keep the password where ps5cast does not read it. ps5cast never takes the password as an option, where other programs could read it, and never writes it anywhere.
- **Not using OBS**: `-obs off`.

### The PS5 source
Once connected, ps5cast adds a **"PS5 (ps5cast)"** Media Source reading `/stream.flv` to the current scene; in Studio Mode, to the preview scene, not on air. Move it, resize it, put it in other scenes, change its other settings: at every connection ps5cast only points it at the stream again and sets the few settings that keep its latency steady (no network buffering, reconnect after 1 s, never restarted or closed when the scene changes); it never adds it twice. Deleted, it comes back at the next connection: pass `-obs off` to keep your own source instead.

Without the connection, add it by hand: Sources → **Media Source** → uncheck "Local File" → Input: `http://<pc-ip>:8080/stream.flv`.

### Sync calibration
The calibration measures how much later the PS5 reaches OBS than your microphone:
1. OBS is connected, with your microphone (Audio Input Capture) and the "PS5 (ps5cast)" source in it.
2. On the PS5, turn the microphone on (the controller's is fine) and pause the game sound.
3. Open `http://localhost:8080/calibrate.html` and click **Start**, or type **c** then Enter in the console.
4. After the countdown, clap 3 times, 2 seconds apart, close to both microphones.

ps5cast listens to OBS's sound meters while you clap, and finds how much later the claps come from the PS5 than from your microphone. The PS5 microphone can then go off again. The precision is about 50 ms, the rate OBS reports its meters at.

The result is saved (`ps5cast/latency.json` in your user settings folder) and applied at once; a failed calibration keeps the previous result. It includes the `/stream.flv` buffer: started later with another `-stream-buffer`, ps5cast adds the difference, so there is no need to calibrate again.

Without a calibration, ps5cast estimates the delay: the stream buffer plus 400 ms for the PS5's encoding, the network and OBS. The console says which one it uses ("1400 ms (estimated…)" or "1380 ms (measured)"), and the calibration page shows it too.

### What ps5cast changes in OBS
When it connects and after every calibration:
- every microphone (Audio Input Capture) gets the delay as its **Sync Offset** (Advanced Audio Properties);
- every webcam (Video Capture Device) gets a **"ps5cast sync"** filter of kind Video Delay (Async), which also delays the webcam's own sound. ps5cast adds it once, then only updates it.

When ps5cast quits, it puts every microphone's own offset back and removes its filters, so that OBS without ps5cast has no late voice. A microphone or webcam added to OBS while ps5cast runs is delayed at the next calibration or connection.

### Limits
- **Scene switches**: a scene you switch to by hand changes at once, while the game in it is a moment behind. Switch a beat later, or while the game is still.
- **Not delayed**: desktop audio (a Discord call is heard live, so ahead of the game), browser sources (alerts) and images.
- **Webcam memory**: the delay holds the webcam's pictures in memory, about 250 MB per second of delay for a 1080p60 webcam.
- **macOS**: use "Video Capture Device", not "Video Capture Device (fast)": the fast one cannot be delayed.
- **Long Wi-Fi stalls**: a stall longer than `-stream-buffer` still shows in OBS, then the stream comes back on its usual delay. A PS5 on Wi-Fi may need `-stream-buffer 2s` or more; no need to calibrate again.

## Options

| Option | Default | Purpose |
|---|---|---|
| `-ip` | auto | local IP of the PC |
| `-upstream` | `1.1.1.1:53` | public DNS for all other queries |
| `-spoof` | `*.contribute.live-video.net,*.global-contribute.live-video.net,live*.twitch.tv` + Twitch's published ingests | exact list of domains redirected to the PC; when set, Twitch's list is not read |
| `-player` | `auto` | `mpv`, `ffplay` or `none` |
| `-http` | `:8080` | web page and HTTP-FLV stream (empty = disabled) |
| `-open` | `auto` | open the page at startup: `auto` (if no mpv), `always`, `never` |
| `-stream-buffer` | `1s` | how late `/stream.flv` runs, up to `10s`; a larger buffer absorbs longer network stalls (a PS5 on Wi-Fi) |
| `-obs` | `auto` | OBS WebSocket server: `auto` (OBS on this PC), `host:port`, or `off`; the password goes in `PS5CAST_OBS_PASSWORD` |
| `-record` | — | also record the stream to a `.flv` file; an existing file is never overwritten (`game-2.flv`, `game-3.flv`…) |
| `-probe443` | `true` | listen on port 443 to detect an RTMPS attempt; pass `-probe443=false` if another program needs that port |
| `-v` | off | log every DNS query, and why the check for a newer version failed |
| `-debug` | off | write the [debug log](#debug-log) from the start |

## Debug log

When the picture lags now and then, the debug log records what is needed to find out why. It is one file per session, `ps5cast-debug-<date>-<time>.log`, created in the folder ps5cast was started from; the console prints its full path.

- **From the start**: run `ps5cast -debug`.
- **While it lags**: type `d` then Enter in the console. During a stream, ps5cast always keeps the last two minutes or so in memory, so the file also holds what happened *before* you turned it on. `d` then Enter again turns it off; turning it on again continues the same file.
- **To mark a moment**: type a few words then Enter (`lag in the menu`). They are written to the log with the time, which helps when the log runs for a whole evening.

Every line starts with the date, the time to the millisecond, and where the measure comes from:

| Source | Every | What it tells |
|---|---|---|
| `log` | — | the console messages, and your notes |
| `stream` | 1 s | how the PS5's stream arrives: bitrate, pictures and keyframes received, `longest_gap` between two pictures, and `late`, how much later than the fastest picture the latest-coming one arrived. A Wi-Fi that stalls shows here |
| `reader` | 1 s | for the mpv window and each viewer of the page: the stream it has not read yet (`waiting`), the timestamp of the last picture it was sent (`sent`), what was skipped to bring it back to the live picture (`dropped`), and for `/stream.flv` the buffer it runs behind (`delay`): its `waiting` is normally about that much |
| `mpv` | 1 s | from the mpv window: playback position (`pos`), speed, sound/picture offset (`avsync`), stream waiting in mpv, pictures per second, pictures dropped, GPU decoding in use (`hwdec`), whether the window is paused (`pause`), has the focus (`focused`) or is minimized (`minimized`), and mpv's own warnings |
| `pc` | 1 s | CPU (average and busiest core), memory, and the traffic of the network interface the PS5 reaches the PC through (`down`/`up`, lost packets) |
| `procs` | 5 s | the five programs that use the most CPU, plus mpv and ps5cast, as shares of one core (250% = two cores and a half) |
| `net` | 5 s | how long the public DNS (`-upstream`) takes to answer: a saturated Internet link shows here |
| `gpu` | 5 s | GPU load. Windows: per GPU and kind of work (`gpu0_3D`, `gpu0_VideoDecode` for mpv, `gpu0_VideoEncode` for Discord). macOS: overall. Linux: AMD only. Only measured while the log is on |

The file never contains the stream key. It does contain everything the console prints, so the local IP addresses of the PC, of the PS5 and of the devices that watched, and the domains the PS5 looked up (all of them with `-v`); and also the PC's model, the options ps5cast was started with and the names of the busiest programs (never their command line). Read it before sending it to someone. It grows by about 2 MB per hour.

The page in the browser does not report its own playback: with it, the `reader` lines tell whether the browser reads the stream as fast as it arrives.

## Troubleshooting

- **It lags now and then**: turn on the [debug log](#debug-log) while it lags (`d` then Enter), let it run a minute, and attach the file when reporting the problem.

- **"port 53 is already in use"**: another service holds the port. Stop it, or run ps5cast on another machine.
  - Windows: connection sharing, Docker or Hyper-V.
  - Linux: usually `systemd-resolved`. Set `DNSStubListener=no` in `/etc/systemd/resolved.conf`, then:
    ```sh
    sudo ln -sf /run/systemd/resolve/resolv.conf /etc/resolv.conf   # without this the PC loses its own DNS
    sudo systemctl restart systemd-resolved
    ```
- **Linux, "permission denied" on port 53**: the `setcap` command from the setup was not run (run it again after every update of the binary).
- **The PS5 broadcasts but nothing arrives**: look at the `dns …` lines in the console. If a new ingest domain shows up, add it with `-spoof "*.contribute.live-video.net,*.global-contribute.live-video.net,live*.twitch.tv,new.domain"`; a `-spoof` list replaces the automatic one, Twitch's published list included. A "Twitch ingest list unavailable" line at startup means only the built-in domains are redirected.
- **"closed without a stream after: …" message**: a device reached the PC over RTMP but no stream followed. The list is how far the exchange went (commands the RTMP library does not know are not listed); include that line when reporting the problem, it never contains the stream key. A "refused, another one is already in progress" line just before means ps5cast itself turned the stream down.
- **"the player was 2.3 s behind: back to the live picture" message**: the window could not keep up for a moment, so ps5cast skipped the late pictures instead of leaving it behind for good. Now and then it is harmless. When it comes back every ten seconds, the PC struggles to play the stream: close what keeps it busy, or use the web page.
- **The window is frozen, or stays late**: press **Enter** in the console. The window is restarted, so share it again in Discord. The console says "the player has stopped reading the stream (paused or frozen)" when mpv takes nothing anymore.
- **The picture shared in Discord freezes while the window is hidden**: mpv keeps drawing a window that is behind other windows or minimized; ffplay, and an mpv too old to know `--force-render`, do not: keep their window visible. Besides, Discord itself cannot capture a minimized window on Windows and macOS. Keep the window open, behind the game or on another screen.
- **"attempts a TLS connection on :443" message**: the PS5 is trying RTMPS (encrypted), which cannot be intercepted. The domain logged just before must not be redirected: pass `-spoof` with the list of domains without that one.
- **"… stopped reading the stream: disconnected" message**: a viewer (often OBS) took nothing while 32 MB of stream piled up: OBS frozen, or its source hidden with "Close file when inactive". It reconnects on its own once it reads again.
- **"OBS not reachable at …" message**: OBS is closed, or its WebSocket server is off (Tools → WebSocket Server Settings). ps5cast keeps trying every 5 seconds without repeating the message; pass `-obs off` if you do not use OBS.
- **"OBS: cannot set up the PS5 source" message**: OBS refused to create or update the source; the reason follows. "OBS already has a … named" means another kind of source took the name "PS5 (ps5cast)": rename it.
- **"OBS: it cannot reach the web server" message**: OBS is on another PC while the web page is off (`-http ""`) or listens on loopback only (`-http 127.0.0.1:…`): start ps5cast with `-http :8080`.
- **"OBS … refused the password" message**: set `PS5CAST_OBS_PASSWORD` to the password shown in OBS → Tools → WebSocket Server Settings → Show Connect Info.
- **"Calibration failed: no clap heard from the PS5" message**: the PS5 microphone is off, or muted in the PS5's broadcast settings ("Include your voice in broadcasts"), or the PS5 source is not playing in OBS.
- **"Calibration failed: the claps gave different delays" message**: other sounds got in the way. Pause the game, clap louder and further apart.
- **"Calibration failed: a clap was heard on one side only" message**: a clap was too faint for one microphone, or came before the countdown ended. Clap louder, after "clap now".
- **"Calibration failed: OBS has no microphone source" message**: add your microphone to OBS as an Audio Input Capture; the calibration compares it with the PS5.
- **"OBS: microphones and webcams delayed by …, except: …" message**: OBS refused some of them; the reason follows. "already has a … filter named "ps5cast sync"" means one of your filters took that name: rename it.
- **Voice or webcam still out of step with the game**: calibrate again (the Wi-Fi, the PS5's video settings or OBS may have changed), with the game paused. If the gap comes and goes, the PS5's connection stalls: raise `-stream-buffer`.
- **"host not allowed" (403) on the web page or in OBS**: open it with `localhost` or the PC's IP address. The console prints the refused name. A machine name such as `my-pc.local` is refused on purpose: it is what stops another website from reading the stream through DNS rebinding.
- **Nothing at all**: check the PC's firewall (inbound ports 53 UDP/TCP and 1935 TCP; private profile on Windows).

## Build

```sh
go build -trimpath -ldflags="-s -w" .
```

For another platform, add `GOOS` and `GOARCH` (for example `GOOS=windows GOARCH=amd64`).

Dependencies: `github.com/miekg/dns`, `github.com/shirou/gopsutil` and `github.com/yusufpapurcu/wmi` (the CPU, memory, network, process and Windows GPU measures of the debug log) and `github.com/yutopp/go-rtmp`, the latter through the fork [`AlanSnt/go-rtmp`](https://github.com/AlanSnt/go-rtmp): the PS5 sends its RTMP `connect` command with transaction ID 0 and only accepts an answer carrying the same ID, which the upstream library does not send. The web player uses [mpegts.js](https://github.com/xqq/mpegts.js) 1.8.2 (Apache-2.0), embedded in the binary.

### Publishing a release

Push a `vX.Y.Z` tag: the [`build.yml`](.github/workflows/build.yml) workflow compiles the four binaries and attaches them to a GitHub release. The tag becomes the version printed at startup.

A tag with a suffix, such as `v0.2.0-alpha`, is published as a pre-release: it never becomes the latest release, so the download links above keep pointing to the last stable version.

```sh
git tag v0.2.0
git push origin v0.2.0
```

## License

[MIT](LICENSE). The embedded mpegts.js is Apache-2.0; its license text ships inside the binary and is served at `/mpegts.js.LICENSE.txt` (source: [`web/mpegts.js.LICENSE.txt`](web/mpegts.js.LICENSE.txt)).

ps5cast is not affiliated with Sony Interactive Entertainment or Twitch.
