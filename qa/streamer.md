# Streamer mode

Automated scenarios run with `go test -race ./...`. End-to-end scenarios publish a test stream with
`ffmpeg ... -f flv rtmp://127.0.0.1:1935/app/key`.

| ID | Mode | Scenario | Expected |
|---|---|---|---|
| STM-1 | Test | A paced reader joins, then a keyframe arrives | The decoder configuration goes out at once, the keyframe exactly 1 s (the buffer) after it arrived |
| STM-2 | Test | A frame arrives 1.4 s late with a 1 s buffer, then a frame on time | The late frame goes out at once; the next one keeps its schedule |
| STM-3 | Test | A paced reader reads nothing while 3 s of stream arrive | It gets every frame, in order, with its own timestamps |
| STM-4 | Test | The first frame is 500 ms slower than the next one | The schedule follows the faster one |
| STM-5 | Test | Every trip gets 1 s longer for good (clock drift) | The first window keeps the old schedule; after two `tripWindow`s, the schedule follows |
| STM-11 | Test | The broadcast ends while a paced reader still holds frames | It gets them, on schedule, before its stream ends |
| STM-12 | Test | The timestamps go back to 0, or a lone frame comes 40 s ahead before they resume | The frame after the jump goes out a buffer after it arrived, not at once |
| STM-13 | Test | A `/stream.flv` reader reads nothing until its queue is full | The console says once "OBS stopped reading the stream: disconnected" |
| STM-6 | Test | Request `/stream.flv` with `-stream-buffer 200ms`, then send a keyframe | Header and configuration at once, the keyframe about 200 ms later |
| STM-7 | Test | Banner with a LAN address | It shows `OBS : …/stream.flv` and `VLC : …/live.flv` |
| STM-8 | End-to-end | Publish 20 s of 1080p60 with `ffmpeg -re`; read `/stream.flv` and `/live.flv` with `ffprobe -show_packets` at the same time | `/stream.flv` holds every packet published, with no timestamp gap; the last packet arrives about 1 s after `/live.flv`'s |
| STM-9 | End-to-end | Start with `-stream-buffer 0`, `-1s` or `11s` | Startup fails with "-stream-buffer must be more than 0 and at most 10s" |
| STM-10 | Manual | During a real PS5 broadcast, add `/stream.flv` as a Media Source in OBS and watch it for 10 min next to the TV | The picture never jumps, and stays the same delay behind the TV |
| OBS-1 | Test | Compute the authentication of the obs-websocket protocol example | `1Ct943GAT+6YQUUX47Ia/ncufilbe6+oD6lY+5kaCu4=` |
| OBS-2 | Test | Connect to a fake OBS without, then with a password, and call `GetVersion` | Connected, its answer decoded, no event subscribed |
| OBS-3 | Test | Connect with no password, or a wrong one, to an OBS that requires one | The error says the password was refused |
| OBS-4 | Test | Call a request OBS fails | The error names the request and OBS's comment |
| OBS-5 | Test | OBS quits while a call waits for its answer | The call fails at once and the client says it is disconnected |
| OBS-6 | Test | `-obs auto` with OBS's `config.json` (port 4460, password), with `PS5CAST_OBS_PASSWORD` set, and `-obs 192.168.1.30:4455` with and without it | Port and password from OBS; the environment password wins; another PC never gets the local password |
| OBS-7 | Test | No OBS settings, the server off in OBS, no password required | Port 4455; marked off; no password sent |
| OBS-8 | Test | OBS starts after ps5cast | Connected once OBS is there; "OBS not reachable" and "OBS connected" are each logged once |
| OBS-11 | Test | Something accepts ps5cast and drops it at once, for 300 ms with a 50 ms retry | A handful of connections, not a loop |
| OBS-12 | Test | An OBS that requires a password never answers `Identify` in time | A timeout, not "refused the password" |
| OBS-13 | Test | `-obs` set to `auto`, `off`, `host:port`, empty, `OFF`, a host without a port | Only the first three are accepted |
| OBS-9 | End-to-end | Start ps5cast without OBS for 12 s, then with `-obs off` | One "OBS not reachable at 127.0.0.1:4455" line; nothing about OBS with `-obs off` |
| OBS-10 | Manual | OBS 30+ on the same PC, WebSocket server on with a password; start ps5cast, then close and reopen OBS | "OBS connected", then "OBS disconnected", then "OBS connected" again, without any setting |
| SRC-1 | Test | Connect to an OBS without the PS5 source | "PS5 (ps5cast)" is created as a Media Source in the current scene, reading `/stream.flv` with no buffering, a 1 s reconnect, no restart or close on scene changes, and GPU decoding |
| SRC-7 | Test | The same in Studio Mode | Created in the preview scene, not on air |
| SRC-2 | Test | The same with an obs-websocket that only sends `currentProgramSceneName` | Created in that scene |
| SRC-3 | Test | Connect twice to an OBS that already has the source, pointing to an old URL, with a color range set and GPU decoding turned off by the user | Never created; its URL and latency settings are set again; the user's settings stay |
| SRC-4 | Test | OBS has no current scene, or already has a Browser source named "PS5 (ps5cast)" | An error naming the problem; nothing is created or changed |
| SRC-5 | Test | URL given to OBS with `-obs auto`, `127.0.0.1:4455`, `localhost:4460`, another PC, another PC with a loopback-only web server, `-http ""` | `http://127.0.0.1:…` for the first three, the LAN address, none, none |
| SRC-6 | Manual | OBS 30+ on the same PC, during a real PS5 broadcast | The source appears and shows the game; moving it to another scene then reconnecting ps5cast leaves it where it is |
| CAL-1 | Test | OBS reports claps on the PC mic at 1, 3, 5 s and from the PS5 0.8 s or 2.5 s later, or two claps only, or one PS5 report a sample early | 800 ms, 2.5 s, 800 ms, 800 ms |
| CAL-2 | Test | The same with game sound raising the PS5 floor, or a faint sound on the mic | 800 ms |
| CAL-3 | Test | Nothing on the PC mic; nothing from the PS5; one clap; claps that do not line up; PS5 claps 3.5 s later; a PS5 clap lost; a clap during the countdown heard only from the PS5; PS5 claps in the same report as the PC's | Each error says why; never a latency shifted by a clap, never 0 |
| CAL-4 | Test | Listen to a fake OBS with two mics, desktop audio and the PS5 source | The loudest mic and the PS5, by the peak before the fader; desktop audio ignored; meters subscribed, then unsubscribed |
| CAL-5 | Test | Calibrate with no microphone source in OBS | "OBS has no microphone source" |
| CAL-6 | Test | Calibrate successfully, then fail with a latency saved before | The result is saved; a failure keeps the earlier one |
| CAL-7 | Test | Start without OBS, twice at once, then again after one | Refused (the status says why), refused, started |
| CAL-8 | Test | `POST /calibrate` from another site, from the page, without Origin; `GET /calibration` | 403; the others start it (503 here: no OBS); the status says why it did not start |
| CAL-11 | Test | Banner with `-obs off` | No calibration line |
| CAL-9 | End-to-end | Start ps5cast without OBS; open `/calibrate.html`, POST `/calibrate` from the page and from another origin, type `c` | 200, 503 "OBS is not connected", 403, the console says why |
| CAL-10 | Manual | OBS with a mic and the PS5 source, PS5 mic on, game paused: calibrate from the page, then from the console | Both report about the same latency (within 100 ms); `latency.json` holds the last one |
| DLY-1 | Test | No calibration, `-stream-buffer 2s` | 2400 ms, estimated |
| DLY-2 | Test | Calibrated at 1800 ms with a 1 s buffer; started with 1 s, 3 s, 0.5 s | 1800, 3800, 1300 ms, measured |
| DLY-3 | Test | A `latency.json` without its stream buffer (1700 ms), buffer 3 s | 1700 ms, measured |
| DLY-4 | Test | A calibration succeeds | The status shows the measured delay; the file holds the buffer it was measured with |
| DLY-7 | Test | Measured 300 ms with a 1 s buffer, started with 200 ms | The estimate, never a delay of 0 or less |
| DLY-8 | Test | No settings folder, a `ps5cast/latency.json` in the current folder | Not read: estimated |
| DLY-9 | Test | Saved with a buffer under 1 ms (0), started with 3 s; a negative saved buffer | 4500 ms measured; the file is not used |
| DLY-5 | End-to-end | Start without a calibration, `-stream-buffer 2s`, then `GET /calibration` | `"delay":{"ms":2400,"measured":false}` |
| DLY-6 | Manual | Calibrate a few times on real hardware (CAL-10), compare the measures with the estimate | Replace `estimatedBeyondBuffer` by the median of the measures, minus the buffer |
| APL-1 | Test | Apply 1400 ms to an OBS with two mics, desktop audio, a Windows and a macOS webcam, a macOS "fast" webcam, and the PS5 source | Both mics get a 1400 ms sync offset; both webcams a "ps5cast sync" Video Delay (Async) filter of 1400 ms; the fast webcam and the rest untouched |
| APL-2 | Test | Apply 1400 ms, then 900 ms | One filter per webcam, now 900 ms; mics at 900 ms |
| APL-3 | Test | OBS refuses one mic's offset | The others are delayed all the same; the error is reported |
| APL-4 | Test | A webcam already has a Color Correction filter named "ps5cast sync" | Reported, left unchanged |
| APL-5 | Test | A calibration succeeds, or fails; OBS refuses part of the new delay | Applied to OBS at once, or OBS left alone; the page says what OBS refused |
| APL-7 | Test | Mics at 200 and 0 ms and a ps5cast filter left by a crash; apply twice, then quit | Offsets back to 200 and 0; no ps5cast filter left; the user's other filters kept |
| APL-8 | Test | ps5cast quits while connected | The connection stays open until OBS is put back |
| APL-6 | Manual | OBS with a mic and a webcam during a real PS5 broadcast, calibrated: say "top" while pressing a button that makes a sound in game, on camera | On the recording, the voice, the lips and the game sound line up (within a frame or two) |
| DOC-1 | Manual | Follow the README's streamer mode quick start from scratch, on Windows and on macOS, with OBS 30+, a mic and a webcam | Connected, the PS5 source shows the game, the calibration succeeds, the voice and the webcam match the game; after quitting ps5cast, the mic offset and the webcam filters are as before |
