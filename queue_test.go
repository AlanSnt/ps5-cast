package main

import (
	"bufio"
	"bytes"
	"log"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

var (
	videoConfig = []byte{0x17, 0, 0, 0, 0, 0xC0}
	sound       = []byte{0xAF, 1, 0x50}
)

// picture returns the body of a video tag. The mark tells the pictures apart.
func picture(keyframe bool, mark byte) []byte {
	if keyframe {
		return []byte{0x17, 1, 0, 0, 0, mark}
	}
	return []byte{0x27, 1, 0, 0, 0, mark}
}

func readAll(queue *liveQueue) []flvTag {
	var tags []flvTag
	for tag, ok := queue.pop(); ok; tag, ok = queue.pop() {
		tags = append(tags, tag)
	}
	return tags
}

func TestLiveReaderAfterAStall(t *testing.T) {
	const key, inter = true, false

	for _, tc := range []struct {
		name   string
		stream []flvTag // received while the reader reads nothing
		want   []flvTag
	}{
		{
			name: "left more than maxLiveLag behind, it resumes at the latest keyframe",
			stream: []flvTag{
				{tagVideo, 1000, picture(key, 1)},
				{tagAudio, 1010, sound},
				{tagVideo, 1500, picture(inter, 2)},
				{tagVideo, 3000, picture(key, 3)},
				{tagVideo, 3016, picture(inter, 4)},
			},
			want: []flvTag{
				{tagVideo, 0, videoConfig},
				{tagVideo, 0, picture(key, 3)}, // takes the timestamp of the first tag dropped
				{tagVideo, 16, picture(inter, 4)},
			},
		},
		{
			name: "left behind twice, its timestamps still have no gap",
			stream: []flvTag{
				{tagVideo, 1000, picture(key, 1)},
				{tagVideo, 2000, picture(key, 2)},
				{tagVideo, 2100, picture(inter, 3)},
				{tagVideo, 3000, picture(key, 4)},
				{tagAudio, 3020, sound},
			},
			want: []flvTag{
				{tagVideo, 0, videoConfig},
				{tagVideo, 0, picture(key, 4)},
				{tagAudio, 20, sound},
			},
		},
		{
			name: "one millisecond past maxLiveLag, it resumes at the keyframe",
			stream: []flvTag{
				{tagVideo, 1000, picture(key, 1)},
				{tagVideo, 1001 + maxLiveLag, picture(key, 2)},
			},
			want: []flvTag{
				{tagVideo, 0, videoConfig},
				{tagVideo, 0, picture(key, 2)},
			},
		},
		{
			name: "however late, it only resumes at a keyframe",
			stream: []flvTag{
				{tagVideo, 1000, picture(key, 1)},
				{tagVideo, 3000, picture(inter, 2)},
			},
			want: []flvTag{
				{tagVideo, 0, videoConfig},
				{tagVideo, 0, picture(key, 1)},
				{tagVideo, 2000, picture(inter, 2)},
			},
		},
		{
			name: "a decoder configuration sent again is not a keyframe to resume at",
			stream: []flvTag{
				{tagVideo, 1000, picture(key, 1)},
				{tagVideo, 3000, videoConfig},
			},
			want: []flvTag{
				{tagVideo, 0, videoConfig},
				{tagVideo, 0, picture(key, 1)},
				{tagVideo, 2000, videoConfig},
			},
		},
		{
			name: "a decoder configuration sent while it was behind moves back with the keyframe",
			stream: []flvTag{
				{tagVideo, 1000, picture(key, 1)},
				{tagVideo, 3000, videoConfig},
				{tagVideo, 4000, picture(key, 2)},
			},
			want: []flvTag{
				{tagVideo, 0, videoConfig},
				{tagVideo, 0, videoConfig},
				{tagVideo, 0, picture(key, 2)},
			},
		},
		{
			name: "within maxLiveLag, it loses nothing",
			stream: []flvTag{
				{tagVideo, 1000, picture(key, 1)},
				{tagVideo, 1200, picture(inter, 2)},
				{tagVideo, 1000 + maxLiveLag, picture(key, 3)},
			},
			want: []flvTag{
				{tagVideo, 0, videoConfig},
				{tagVideo, 0, picture(key, 1)},
				{tagVideo, 200, picture(inter, 2)},
				{tagVideo, maxLiveLag, picture(key, 3)},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sink := liveSink(t)
			sink.Write(tagVideo, 0, videoConfig)
			reader, ok := sink.AddClient("viewer", 0)
			if !ok {
				t.Fatal("AddClient refused a reader during a stream")
			}

			for _, tag := range tc.stream {
				sink.Write(tag.kind, tag.ts, tag.data)
			}

			if got := readAll(reader); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("the reader got\n%v\nwant\n%v", got, tc.want)
			}
		})
	}
}

// consoleDuring returns what the console receives until the test ends.
func consoleDuring(t *testing.T) *bytes.Buffer {
	t.Helper()
	var logged bytes.Buffer
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	return &logged
}

// The console says why the picture jumped. When the reader then reads nothing
// at all (a paused or frozen window), it says so once and stays quiet.
func TestReaderThatStopsReadingIsReportedOnce(t *testing.T) {
	sink := liveSink(t)
	reader, _ := sink.AddClient("the window", 0)
	logged := consoleDuring(t)

	sink.Write(tagVideo, 0, picture(true, 1))
	reader.pop()
	for ts := uint32(2000); ts <= 8000; ts += 2000 {
		sink.Write(tagVideo, ts, picture(true, 2))
	}

	for message, want := range map[string]int{
		"the window was 2.0 s behind: back to the live picture": 1,
		"the window has stopped reading":                        1,
	} {
		if got := strings.Count(logged.String(), message); got != want {
			t.Errorf("%q logged %d times, want %d:\n%s", message, got, want, logged.String())
		}
	}
}

// A reader that never keeps up (weak Wi-Fi, slow PC) is brought back at every
// keyframe: the console must not get a line each time.
func TestReaderOftenBehindDoesNotFloodTheConsole(t *testing.T) {
	sink := liveSink(t)
	reader, _ := sink.AddClient("the window", 0)
	logged := consoleDuring(t)

	for ts := uint32(0); ts <= 8000; ts += 2000 {
		sink.Write(tagVideo, ts, picture(true, 1))
		sink.Write(tagVideo, ts+100, picture(false, 2))
		reader.pop() // reads, but never the whole of it
	}

	if got := strings.Count(logged.String(), "behind"); got != 1 {
		t.Errorf("the reader was reported behind %d times in a row, want once:\n%s", got, logged.String())
	}
	if strings.Contains(logged.String(), "stopped reading") {
		t.Errorf("a reader that still reads was reported as stopped:\n%s", logged.String())
	}
}

// A reader that reads as the stream comes is never brought forward, however
// long the stream lasts.
func TestLiveReaderThatKeepsUpLosesNothing(t *testing.T) {
	sink := liveSink(t)
	reader, _ := sink.AddClient("viewer", 0)

	var got, want []flvTag
	for ts := uint32(0); ts < 10*maxLiveLag; ts += 100 {
		sink.Write(tagVideo, ts, picture(true, byte(ts/100)))
		want = append(want, flvTag{tagVideo, ts, picture(true, byte(ts/100))})
		got = append(got, readAll(reader)...)
	}

	if !reflect.DeepEqual(got, want) {
		t.Errorf("the reader got\n%v\nwant\n%v", got, want)
	}
}

// fakeClock is a clock that only moves when the test says so.
type fakeClock struct{ at time.Time }

func (c *fakeClock) now() time.Time           { return c.at }
func (c *fakeClock) advance(by time.Duration) { c.at = c.at.Add(by) }

// streamReader joins a stream as a paced reader with the given delay, on a
// clock the test moves.
func streamReader(t *testing.T, delay time.Duration) (*Sink, *liveQueue, *fakeClock) {
	t.Helper()
	sink := liveSink(t)
	sink.Write(tagVideo, 0, videoConfig)
	clock := &fakeClock{at: time.Unix(1000, 0)}
	reader, ok := sink.AddClient("OBS", delay)
	if !ok {
		t.Fatal("AddClient refused a reader during a stream")
	}
	reader.clock = clock.now
	return sink, reader, clock
}

// A paced reader gets each frame exactly delay after the fastest trip, so
// the latency OBS sees does not change.
func TestStreamReaderGetsEachFrameAfterTheDelay(t *testing.T) {
	sink, reader, clock := streamReader(t, time.Second)
	if got := readAll(reader); !reflect.DeepEqual(got, []flvTag{{tagVideo, 0, videoConfig}}) {
		t.Fatalf("before any frame, the reader got %v, want the decoder configuration at once", got)
	}

	sink.Write(tagVideo, 5000, picture(true, 1))
	clock.advance(999 * time.Millisecond)
	if got := readAll(reader); got != nil {
		t.Fatalf("1 ms before the delay, the reader got %v", got)
	}
	clock.advance(time.Millisecond)
	if got := readAll(reader); !reflect.DeepEqual(got, []flvTag{{tagVideo, 0, picture(true, 1)}}) {
		t.Fatalf("at the delay, the reader got %v", got)
	}
}

// A frame that arrives later than the delay goes out at once, and does not
// push the frames after it back: they keep their schedule.
func TestStreamReaderAbsorbsALateFrame(t *testing.T) {
	sink, reader, clock := streamReader(t, time.Second)
	readAll(reader)
	start := clock.at
	arrive := func(at time.Duration, ts uint32, mark byte) {
		clock.at = start.Add(at)
		sink.Write(tagVideo, ts, picture(mark == 1, mark))
	}

	arrive(0, 0, 1)
	arrive(1500*time.Millisecond, 100, 2) // 1.4 s late: more than the delay
	if got := readAll(reader); len(got) != 2 {
		t.Fatalf("1.5 s in, the reader got %v, want both frames", got)
	}

	arrive(2000*time.Millisecond, 2000, 3)
	clock.at = start.Add(2999 * time.Millisecond)
	if got := readAll(reader); got != nil {
		t.Fatalf("a frame on time went out early, after a late one: %v", got)
	}
	clock.at = start.Add(3000 * time.Millisecond)
	if got := readAll(reader); len(got) != 1 {
		t.Fatalf("the frame on time did not go out on schedule: %v", got)
	}
}

// Unlike a live reader, a paced reader that reads nothing for a while loses
// no frame: it gets them all, in order, with their own timestamps.
func TestStreamReaderNeverDropsFrames(t *testing.T) {
	sink, reader, clock := streamReader(t, time.Second)
	readAll(reader)

	var want []flvTag
	for ts := uint32(0); ts <= 3000; ts += 500 {
		sink.Write(tagVideo, ts, picture(ts%1000 == 0, byte(ts/500)))
		want = append(want, flvTag{tagVideo, ts, picture(ts%1000 == 0, byte(ts/500))})
	}
	clock.advance(time.Hour)

	if got := readAll(reader); !reflect.DeepEqual(got, want) {
		t.Errorf("the reader got\n%v\nwant\n%v", got, want)
	}
}

// dueAfter checks that the reader gets one frame at exactly at, not before.
func dueAfter(t *testing.T, reader *liveQueue, clock *fakeClock, at time.Time) {
	t.Helper()
	clock.at = at.Add(-time.Millisecond)
	if got := readAll(reader); got != nil {
		t.Fatalf("a frame went out early: %v", got)
	}
	clock.at = at
	if got := readAll(reader); len(got) != 1 {
		t.Fatalf("the frame did not go out on schedule: %v", got)
	}
}

// When the first frame was slowed down, the schedule moves to the first
// faster trip: the delay is counted from the fastest trip.
func TestStreamReaderCountsFromTheFastestTrip(t *testing.T) {
	sink, reader, clock := streamReader(t, time.Second)
	readAll(reader)
	start := clock.at

	clock.at = start.Add(500 * time.Millisecond)
	sink.Write(tagVideo, 0, picture(true, 1)) // 500 ms slower than the next one
	clock.at = start.Add(1000 * time.Millisecond)
	sink.Write(tagVideo, 1000, picture(false, 2))
	clock.at = start.Add(1500 * time.Millisecond)
	readAll(reader) // the slow first frame, due on its own trip

	dueAfter(t, reader, clock, start.Add(2000*time.Millisecond))
}

// The PS5's clock and the PC's never run at exactly the same speed. When the
// trips get longer for good, the schedule follows within two tripWindows,
// instead of eating the delay until frames go out irregularly. Within that
// time, the fastest trip still holds.
func TestStreamReaderFollowsClockDrift(t *testing.T) {
	sink, reader, clock := streamReader(t, time.Second)
	readAll(reader)
	start := clock.at
	sink.Write(tagVideo, 0, picture(true, 1))
	clock.advance(time.Second)
	readAll(reader)

	for _, step := range []struct {
		arrival, due time.Duration
	}{
		{tripWindow + time.Second, tripWindow + time.Second},         // 1 s slower: the first trip still counts
		{2*tripWindow + 2*time.Second, 2*tripWindow + 3*time.Second}, // the first trip is forgotten
	} {
		clock.at = start.Add(step.arrival)
		ts := uint32((step.arrival - time.Second).Milliseconds())
		sink.Write(tagVideo, ts, picture(true, 2))
		dueAfter(t, reader, clock, start.Add(step.due))
	}
}

// When the broadcast ends, a paced reader still gets the frames its buffer
// holds, on schedule: the last second of the stream is not cut.
func TestStreamReaderGetsItsBufferWhenTheStreamEnds(t *testing.T) {
	queue := newLiveQueue("OBS", 50*time.Millisecond)
	queue.writeTag(flvTag{tagVideo, 0, picture(true, 1)})
	queue.Close()

	var got bytes.Buffer
	if err := queue.copyTo(&got, nil); err != nil {
		t.Fatal(err)
	}
	var want bytes.Buffer
	stream := bufio.NewWriter(&want)
	stream.Write(flvHeader)
	encodeTag(stream, flvTag{tagVideo, 0, picture(true, 1)})
	stream.Flush()
	if !bytes.Equal(got.Bytes(), want.Bytes()) {
		t.Errorf("the reader got %d bytes, want the header and the frame (%d bytes)", got.Len(), want.Len())
	}
}

// When the PS5's timestamps go back (an encoder restart, or a lone frame far
// ahead before they resume), the old fastest trip means nothing anymore: the
// schedule starts again from the frame after the jump, instead of sending
// every frame at once, unbuffered, until that trip is forgotten.
func TestStreamReaderStartsAgainWhenTimestampsGoBack(t *testing.T) {
	for _, tc := range []struct {
		name  string
		jumps []uint32 // timestamps sent at 21 s, 20 ms apart
	}{
		{"back to zero", []uint32{0}},
		{"a lone frame far ahead", []uint32{60000, 21020}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sink, reader, clock := streamReader(t, time.Second)
			readAll(reader)
			start := clock.at
			sink.Write(tagVideo, 0, picture(true, 1))
			clock.at = start.Add(20 * time.Second)
			sink.Write(tagVideo, 20000, picture(false, 2))
			clock.at = start.Add(21 * time.Second)
			readAll(reader)

			for _, ts := range tc.jumps {
				sink.Write(tagVideo, ts, picture(false, 3))
				clock.advance(20 * time.Millisecond)
			}
			arrival := clock.at.Add(-20 * time.Millisecond)

			clock.at = arrival.Add(time.Second - time.Millisecond)
			if got := readAll(reader); len(got) > len(tc.jumps)-1 {
				t.Fatalf("after the jump, frames went out unbuffered: %v", got)
			}
			clock.at = arrival.Add(time.Second)
			if got := readAll(reader); len(got) != 1 {
				t.Fatalf("the frame after the jump did not go out a buffer after it arrived: %v", got)
			}
		})
	}
}

// OBS frozen, or its source hidden: the reader stops reading and is
// disconnected once its queue is full. The console must say so.
func TestReaderDisconnectedForNotReadingIsReported(t *testing.T) {
	sink := liveSink(t)
	sink.AddClient("OBS", time.Second)
	logged := consoleDuring(t)

	frame := make([]byte, 1<<20)
	frame[0] = 0x27
	for ts := uint32(0); ts < 40; ts++ {
		sink.Write(tagVideo, ts, append([]byte{0x17, 1, 0, 0, 0}, frame...))
	}

	if got := strings.Count(logged.String(), "OBS stopped reading the stream: disconnected"); got != 1 {
		t.Errorf("the disconnection was logged %d times, want once:\n%s", got, logged.String())
	}
}
