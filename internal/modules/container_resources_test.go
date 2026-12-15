package modules

import (
	"encoding/binary"
	"strings"
	"testing"

	"metronome/internal/apperr"
)

func dockerLogFrame(stream byte, payload string) []byte {
	frame := make([]byte, 8+len(payload))
	frame[0] = stream
	binary.BigEndian.PutUint32(frame[4:8], uint32(len(payload)))
	copy(frame[8:], payload)
	return frame
}

func TestDecodeContainerLogs(t *testing.T) {
	framed := append(dockerLogFrame(1, "hello stdout\n"), dockerLogFrame(2, "hello stderr\n")...)
	if got := decodeContainerLogs(framed); got != "hello stdout\nhello stderr\n" {
		t.Fatalf("framed logs = %q", got)
	}
	binaryOut := append(dockerLogFrame(1, "binary\x00\xff\n"), dockerLogFrame(2, "line two\n")...)
	if got := decodeContainerLogs(binaryOut); got != "binary\x00\xff\nline two\n" {
		t.Fatalf("binary framed logs = %q", got)
	}
	if got := decodeContainerLogs([]byte("plain tty log\n")); got != "plain tty log\n" {
		t.Fatalf("raw logs = %q", got)
	}
	if got := decodeContainerLogs(nil); got != "" {
		t.Fatalf("empty logs = %q", got)
	}
	big := strings.Repeat("x", maxContainerLogBytes+10)
	clamped := clampContainerLogs(big)
	if len(clamped) > maxContainerLogBytes+len("[earlier output truncated]\n") {
		t.Fatalf("clamped length = %d", len(clamped))
	}
	if !strings.HasPrefix(clamped, "[earlier output truncated]\n") {
		t.Fatalf("clamped prefix missing")
	}
}

func TestDockerLogDecoderIncremental(t *testing.T) {
	framed := append(dockerLogFrame(1, "one\n"), dockerLogFrame(2, "two\n")...)
	var out strings.Builder
	dec := dockerLogDecoder{}
	emit := func(text string) error {
		out.WriteString(text)
		return nil
	}
	for i := 0; i < len(framed); i++ {
		if err := dec.push(framed[i:i+1], emit); err != nil {
			t.Fatal(err)
		}
	}
	if err := dec.flush(emit); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); got != "one\ntwo\n" {
		t.Fatalf("incremental framed logs = %q", got)
	}
}

func TestStackContainerLogsRejectsInvalidID(t *testing.T) {
	_, err := StackContainerLogs(&Context{}, "", "bad id", 100)
	apiErr, ok := err.(*apperr.Error)
	if !ok || apiErr.Code != 400 || apiErr.Msg != "invalid container id" {
		t.Fatalf("err = %#v", err)
	}
	_, err = StackContainerLogs(&Context{}, "", "  ", 100)
	apiErr, ok = err.(*apperr.Error)
	if !ok || apiErr.Code != 400 || apiErr.Msg != "container id is required" {
		t.Fatalf("blank id err = %#v", err)
	}
}
