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
