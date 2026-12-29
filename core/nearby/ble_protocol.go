package nearby

import (
	"encoding/binary"
	"errors"
	"fmt"
)

const (
	bleFrameHeaderSize = 8
	bleFrameVersion    = 1
	maxBLEMessageSize  = 65535
)

type bleFrame struct {
	messageID uint16
	offset    int
	total     int
	payload   []byte
}

func fragmentBLEMessage(messageID uint16, message []byte, maxPacketSize int) ([][]byte, error) {
	if len(message) == 0 || len(message) > maxBLEMessageSize || maxPacketSize <= bleFrameHeaderSize {
		return nil, errors.New("nearby message or BLE packet size is invalid")
	}
	capacity := maxPacketSize - bleFrameHeaderSize
	frames := make([][]byte, 0, (len(message)+capacity-1)/capacity)
	for offset := 0; offset < len(message); {
		end := min(len(message), offset+capacity)
		packet := make([]byte, bleFrameHeaderSize+end-offset)
		packet[0] = bleFrameVersion
		binary.BigEndian.PutUint16(packet[2:4], messageID)
		binary.BigEndian.PutUint16(packet[4:6], uint16(offset))
		binary.BigEndian.PutUint16(packet[6:8], uint16(len(message)))
		copy(packet[bleFrameHeaderSize:], message[offset:end])
		frames = append(frames, packet)
		offset = end
	}
	return frames, nil
}

func decodeBLEFrame(packet []byte) (bleFrame, error) {
	if len(packet) < bleFrameHeaderSize || packet[0] != bleFrameVersion || packet[1] != 0 {
		return bleFrame{}, errors.New("invalid nearby BLE frame header")
	}
	frame := bleFrame{
		messageID: binary.BigEndian.Uint16(packet[2:4]),
		offset:    int(binary.BigEndian.Uint16(packet[4:6])),
		total:     int(binary.BigEndian.Uint16(packet[6:8])),
		payload:   packet[bleFrameHeaderSize:],
	}
	if frame.total == 0 || frame.offset >= frame.total || frame.offset+len(frame.payload) > frame.total {
		return bleFrame{}, errors.New("invalid nearby BLE frame payload bounds")
	}
	return frame, nil
}

type bleFrameAssembler struct {
	messageID uint16
	total     int
	offset    int
	buffer    []byte
	active    bool
}

func (a *bleFrameAssembler) reset() {
	*a = bleFrameAssembler{}
}

func (a *bleFrameAssembler) push(frame bleFrame) ([]byte, error) {
	if frame.offset == 0 {
		a.reset()
		a.active = true
		a.messageID = frame.messageID
		a.total = frame.total
	}
	if !a.active || a.messageID != frame.messageID || a.total != frame.total || a.offset != frame.offset {
		a.reset()
		return nil, errors.New("nearby BLE frame arrived out of order or changed its message")
	}
	if len(a.buffer)+len(frame.payload) > maxBLEMessageSize {
		a.reset()
		return nil, errors.New("nearby BLE message exceeds declared capacity")
	}
	a.buffer = append(a.buffer, frame.payload...)
	a.offset += len(frame.payload)
	if a.offset > a.total {
		a.reset()
		return nil, errors.New("nearby BLE message exceeds declared size")
	}
	if a.offset < a.total {
		return nil, nil
	}
	message := a.buffer
	a.reset()
	if len(message) == 0 {
		return nil, fmt.Errorf("nearby BLE message is empty")
	}
	return message, nil
}
