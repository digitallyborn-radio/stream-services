package stream

import (
	"io"
	"log/slog"
	"time"
)

// Every track is decoded to this one format before it reaches the encoder, so
// a library with mixed bit depths and sample rates can't corrupt the stream.
const (
	sampleRate = 48000
	channels   = 2
	pcmFormat  = "s16le"
	frameSize  = channels * 2
)

func pcmBytes(d time.Duration) int64 {
	seconds, rest := int64(d/time.Second), int64(d%time.Second)
	return (seconds*sampleRate + rest*sampleRate/int64(time.Second)) * frameSize
}

type silence struct{}

func (silence) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}

const (
	silenceLevel = 33 // peak sample value, about -60 dBFS
	silenceLimit = 30 * time.Second
)

// monitor passes PCM through and reports dead air. A stream can look healthy
// from outside (process up, segments written) while carrying no audio, so the
// samples themselves are what has to be checked.
type monitor struct {
	w      io.Writer
	log    *slog.Logger
	silent int64 // bytes since the last audible sample
	odd    []byte
	alert  bool
}

func (m *monitor) Write(p []byte) (int, error) {
	m.observe(p)
	return m.w.Write(p)
}

func (m *monitor) observe(p []byte) {
	if len(m.odd) == 1 && len(p) > 0 {
		m.sample(m.odd[0], p[0])
		p, m.odd = p[1:], m.odd[:0]
	}
	for ; len(p) >= 2; p = p[2:] {
		m.sample(p[0], p[1])
	}
	m.odd = append(m.odd, p...)

	if !m.alert && m.silent >= pcmBytes(silenceLimit) {
		m.alert = true
		m.log.Error("dead air: station is streaming silence", "for_at_least", silenceLimit)
	}
}

func (m *monitor) sample(lo, hi byte) {
	if v := int16(uint16(lo) | uint16(hi)<<8); v > silenceLevel || v < -silenceLevel {
		if m.alert {
			m.log.Info("audio is back")
		}
		m.silent, m.alert = 0, false
		return
	}
	m.silent += 2
}
