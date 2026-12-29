package nearby

import (
	"bytes"
	"testing"
)

func TestBLEFragmentAndReassemble(t *testing.T) {
	message := bytes.Repeat([]byte("nearby-配置-"), 4000)
	if len(message) > maxBLEMessageSize {
		t.Fatal("fixture too large")
	}
	frames, err := fragmentBLEMessage(42, message, 128)
	if err != nil {
		t.Fatal(err)
	}
	var assembler bleFrameAssembler
	for i, packet := range frames {
		frame, decodeErr := decodeBLEFrame(packet)
		if decodeErr != nil {
			t.Fatal(decodeErr)
		}
		complete, pushErr := assembler.push(frame)
		if pushErr != nil {
			t.Fatal(pushErr)
		}
		if i < len(frames)-1 && complete != nil {
			t.Fatal("partial frame returned a complete message")
		}
		if i == len(frames)-1 && !bytes.Equal(complete, message) {
			t.Fatal("reassembled message differs")
		}
	}
}

func TestBLEFrameRejectsInvalidSequences(t *testing.T) {
	frames, err := fragmentBLEMessage(7, []byte("abcdefghij"), bleFrameHeaderSize)
	if err == nil || len(frames) != 0 {
		t.Fatal("packet size without payload capacity must fail")
	}
	frames, err = fragmentBLEMessage(7, []byte("abcdefghij"), bleFrameHeaderSize+4)
	if err != nil {
		t.Fatal(err)
	}
	var assembler bleFrameAssembler
	first, _ := decodeBLEFrame(frames[0])
	if _, err = assembler.push(first); err != nil {
		t.Fatal(err)
	}
	second, _ := decodeBLEFrame(frames[1])
	second.total++
	if _, err = assembler.push(second); err == nil {
		t.Fatal("changed total must fail")
	}
	bad, _ := decodeBLEFrame(frames[0])
	bad.offset = 2
	if _, err = assembler.push(bad); err == nil {
		t.Fatal("out-of-order offset must fail")
	}
	if _, err = decodeBLEFrame([]byte{1, 0, 0, 1}); err == nil {
		t.Fatal("short frame must fail")
	}
}
