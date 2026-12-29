package stream

import (
	"encoding/binary"
	"errors"
	"strings"
	"time"

	"github.com/digitallyborn-radio/stream-services/internal/schedule"
)

// Track information travels inside the stream as timed ID3 tags, the way
// Apple's "Timed Metadata for HTTP Live Streaming" describes. A player then
// knows what it is playing however far behind the broadcast it runs. ffmpeg
// can't write these tags, so they are added to its finished segments.

const (
	packetSize = 188
	ptsRate    = 90000
	ptsMask    = 1<<33 - 1 // timestamps wrap after 26.5 hours
	maxPID     = 0x1fff

	id3StreamType = 0x15
	maxTagText    = 1000 // bytes, more than any sensible title
)

var errSegment = errors.New("unexpected MPEG-TS layout")

// tagger adds ID3 tags to the segments of one encoder run.
type tagger struct {
	playlist *schedule.Playlist
	epoch    time.Time
	position time.Time // where in the schedule the run's first segment starts

	begun      bool
	pts        uint64        // of the start of the latest segment
	elapsed    time.Duration // from the first segment to the latest
	continuity byte
}

// tag returns the segment with the current track at its start, for players that
// join there, and every later track at the moment it begins. Segments have to
// be passed in order. Skipping some is fine.
func (t *tagger) tag(segment []byte) ([]byte, error) {
	if len(segment) == 0 || len(segment)%packetSize != 0 {
		return nil, errSegment
	}
	out := make([]byte, 0, len(segment)+20*packetSize)
	pmtPID, audioPID, id3PID := -1, -1, -1
	var index int
	var nextAt time.Duration // when the next track starts, after segment start
	started := false

	for ; len(segment) > 0; segment = segment[packetSize:] {
		packet := segment[:packetSize]
		if packet[0] != 0x47 {
			return nil, errSegment
		}
		pid := int(binary.BigEndian.Uint16(packet[1:]) & maxPID)
		payload, first := payloadOf(packet)
		switch {
		case pid == 0 && first:
			section, err := sectionOf(payload)
			if err != nil || len(section) < 16 {
				return nil, errSegment
			}
			pmtPID = int(binary.BigEndian.Uint16(section[10:]) & maxPID)
		case pid == pmtPID && first:
			var err error
			if packet, audioPID, id3PID, err = announceID3(packet, payload); err != nil {
				return nil, err
			}
		case pid == audioPID && first:
			pts, ok := ptsOf(payload)
			if !ok {
				return nil, errSegment
			}
			if !started {
				started = true
				if t.begun {
					t.elapsed += ptsDuration(pts - t.pts)
				}
				t.begun, t.pts = true, pts
				var into time.Duration
				index, into = t.playlist.At(t.epoch, t.position.Add(t.elapsed))
				nextAt = t.playlist.Track(index).Duration - into
				out = t.appendTag(out, id3PID, pts, t.playlist.Track(index))
			}
			for ptsDuration(pts-t.pts) >= nextAt {
				index++
				at := t.pts + uint64(nextAt.Seconds()*ptsRate)
				out = t.appendTag(out, id3PID, at, t.playlist.Track(index))
				nextAt += t.playlist.Track(index).Duration
			}
		}
		out = append(out, packet...)
	}
	if !started {
		return nil, errSegment
	}
	return out, nil
}

func ptsDuration(ticks uint64) time.Duration {
	return time.Duration(ticks&ptsMask) * time.Second / ptsRate
}

// payloadOf returns a packet's payload and whether a new unit starts in it.
func payloadOf(packet []byte) ([]byte, bool) {
	start := 4
	if packet[3]&0x20 != 0 { // adaptation field
		start += 1 + int(packet[4])
	}
	if packet[3]&0x10 == 0 || start >= packetSize {
		return nil, false
	}
	return packet[start:], packet[1]&0x40 != 0
}

// sectionOf returns the table section that starts in payload, with its CRC.
func sectionOf(payload []byte) ([]byte, error) {
	if len(payload) < 4 || int(payload[0])+4 > len(payload) {
		return nil, errSegment
	}
	section := payload[1+int(payload[0]):]
	length := 3 + int(binary.BigEndian.Uint16(section[1:])&0xfff)
	if length > len(section) {
		return nil, errSegment // continues in another packet
	}
	return section[:length], nil
}

// announceID3 adds an ID3 stream to the packet holding the program map, and
// returns it with the PIDs of the audio and of the new stream.
func announceID3(packet, payload []byte) (amended []byte, audioPID, id3PID int, err error) {
	section, err := sectionOf(payload)
	if err != nil || len(section) < 16 {
		return nil, 0, 0, errSegment
	}
	infoLength := int(binary.BigEndian.Uint16(section[10:]) & 0xfff)
	streamsAt, end := 12+infoLength, len(section)-4
	if streamsAt+5 > end {
		return nil, 0, 0, errSegment
	}
	// The encoder's only stream is the audio.
	audioPID = int(binary.BigEndian.Uint16(section[streamsAt+1:]) & maxPID)
	id3PID = audioPID + 1

	pointer := []byte{0x25, 15, 0xff, 0xff, 'I', 'D', '3', ' ', 0xff, 'I', 'D', '3', ' ', 0, 0x1f, section[3], section[4]}
	descriptor := []byte{0x26, 13, 0xff, 0xff, 'I', 'D', '3', ' ', 0xff, 'I', 'D', '3', ' ', 0, 0x0f}

	table := append([]byte{}, section[:streamsAt]...)
	table = append(table, pointer...)
	table = append(table, section[streamsAt:end]...)
	table = append(table, id3StreamType)
	table = binary.BigEndian.AppendUint16(table, 0xe000|uint16(id3PID))
	table = binary.BigEndian.AppendUint16(table, 0xf000|uint16(len(descriptor)))
	table = append(table, descriptor...)
	binary.BigEndian.PutUint16(table[1:], 0xb000|uint16(len(table)-3+4))
	binary.BigEndian.PutUint16(table[10:], 0xf000|uint16(infoLength+len(pointer)))
	table = binary.BigEndian.AppendUint32(table, crc32MPEG(table))

	amended = append([]byte{}, packet[:packetSize-len(payload)]...)
	amended = append(amended, 0) // the section starts right away
	amended = append(amended, table...)
	if len(amended) > packetSize {
		return nil, 0, 0, errSegment
	}
	for len(amended) < packetSize {
		amended = append(amended, 0xff)
	}
	return amended, audioPID, id3PID, nil
}

// crc32MPEG isn't in hash/crc32, which only has the bit-reversed variants.
func crc32MPEG(data []byte) uint32 {
	crc := ^uint32(0)
	for _, b := range data {
		crc ^= uint32(b) << 24
		for range 8 {
			if crc&(1<<31) != 0 {
				crc = crc<<1 ^ 0x04c11db7
			} else {
				crc <<= 1
			}
		}
	}
	return crc
}

func ptsOf(pes []byte) (uint64, bool) {
	if len(pes) < 14 || pes[0] != 0 || pes[1] != 0 || pes[2] != 1 || pes[7]&0x80 == 0 {
		return 0, false
	}
	p := pes[9:]
	return uint64(p[0]&0x0e)<<29 | uint64(p[1])<<22 | uint64(p[2]&0xfe)<<14 | uint64(p[3])<<7 | uint64(p[4])>>1, true
}

// appendTag appends the packets of an ID3 tag for track, shown from pts on.
func (t *tagger) appendTag(out []byte, pid int, pts uint64, track schedule.Track) []byte {
	tag := id3Tag(track)
	pts &= ptsMask
	pes := []byte{0, 0, 1, 0xbd, 0, 0, 0x84, 0x80, 5,
		0x21 | byte(pts>>29)&0x0e, byte(pts >> 22), byte(pts>>14) | 1, byte(pts >> 7), byte(pts<<1) | 1}
	binary.BigEndian.PutUint16(pes[4:], uint16(len(pes)-6+len(tag)))
	pes = append(pes, tag...)

	start := byte(0x40)
	for len(pes) > 0 {
		n := min(len(pes), packetSize-4)
		out = append(out, 0x47, start|byte(pid>>8), byte(pid), 0x10|t.continuity)
		if padding := packetSize - 4 - n; padding > 0 {
			out[len(out)-1] |= 0x20
			out = append(out, byte(padding-1))
			for i := range padding - 1 {
				if i == 0 {
					out = append(out, 0) // no adaptation flags
				} else {
					out = append(out, 0xff)
				}
			}
		}
		out = append(out, pes[:n]...)
		pes = pes[n:]
		start = 0
		t.continuity = (t.continuity + 1) & 0x0f
	}
	return out
}

func id3Tag(track schedule.Track) []byte {
	var frames []byte
	for _, f := range []struct{ id, text string }{
		{"TIT2", track.Title},
		{"TPE1", track.Artist},
		{"TALB", track.Album},
	} {
		if f.text == "" {
			continue
		}
		text := strings.ToValidUTF8(f.text[:min(len(f.text), maxTagText)], "")
		frames = append(frames, f.id...)
		frames = appendSyncsafe(frames, len(text)+1)
		frames = append(frames, 0, 0, 3) // no flags, UTF-8
		frames = append(frames, text...)
	}
	tag := appendSyncsafe([]byte{'I', 'D', '3', 4, 0, 0}, len(frames))
	return append(tag, frames...)
}

func appendSyncsafe(b []byte, n int) []byte {
	return append(b, byte(n>>21)&0x7f, byte(n>>14)&0x7f, byte(n>>7)&0x7f, byte(n)&0x7f)
}
