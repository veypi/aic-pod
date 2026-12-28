//go:build !aic_desktop || (!darwin && !windows && !linux)

package nearby

import (
	"context"
	"errors"
)

func BLESupported() bool { return false }

type unsupportedBLETransport struct{}

func (unsupportedBLETransport) Scan(context.Context) (<-chan Device, error) {
	return nil, errors.New("nearby BLE requires a desktop build on macOS, Windows or Linux")
}

func (unsupportedBLETransport) Open(context.Context, Device) (Channel, error) {
	return nil, errors.New("nearby BLE requires a desktop build on macOS, Windows or Linux")
}

func NewBLETransport() Transport { return unsupportedBLETransport{} }
