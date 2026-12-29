//go:build aic_desktop && (darwin || windows || linux)

package nearby

import (
	"context"
	"errors"
	"strings"

	"tinygo.org/x/bluetooth"
)

// blePairer 在原生 GATT 通道上使用平台的显式配对能力。仅 Windows 实现非空：
// CoreBluetooth 会在加密特征值访问时自动阻塞配对，而 WinRT 不会在外设 Security
// Request 后可靠完成配对，tinygo 也未调用 PairAsync。
type blePairer interface {
	EnsurePaired(ctx context.Context, address bluetooth.Address) error
	RecoverAuth(ctx context.Context, address bluetooth.Address) error
}

// isBLEAuthSecurityError 识别链路未加密/绑定失效导致的 ATT 拒绝。
// tinygo Windows 路径把 HRESULT（facility 0x65）格式化为字符串，其它平台可能返回
// AttributeProtocolError 值，两条路径都要覆盖。只把 0x05（认证不足）与 0x0F（加密不足）
// 视为可通过重新配对恢复的鉴权错误。
func isBLEAuthSecurityError(err error) bool {
	if err == nil {
		return false
	}
	var att bluetooth.AttributeProtocolError
	if errors.As(err, &att) {
		code := uint8(att)
		return code == 0x05 || code == 0x0F
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "bluetooth att error (code 0x0005)") ||
		strings.Contains(msg, "bluetooth att error (code 0x000f)")
}

// 以下状态码来自 Windows SDK Windows.Devices.Enumeration 官方元数据。
const (
	devicePairingStatusPaired            int32 = 0
	devicePairingStatusAlreadyPaired     int32 = 3
	deviceUnpairingStatusUnpaired        int32 = 0
	deviceUnpairingStatusAlreadyUnpaired int32 = 1
)

func pairStatusOK(status int32) bool {
	return status == devicePairingStatusPaired || status == devicePairingStatusAlreadyPaired
}

func unpairStatusOK(status int32) bool {
	return status == deviceUnpairingStatusUnpaired || status == deviceUnpairingStatusAlreadyUnpaired
}

func pairStatusLabel(status int32) string {
	switch status {
	case 0:
		return "Paired"
	case 1:
		return "NotReadyToPair"
	case 2:
		return "NotPaired"
	case 3:
		return "AlreadyPaired"
	case 4:
		return "ConnectionRejected"
	case 5:
		return "TooManyConnections"
	case 6:
		return "HardwareFailure"
	case 7:
		return "AuthenticationTimeout"
	case 8:
		return "AuthenticationNotAllowed"
	case 9:
		return "AuthenticationFailure"
	case 10:
		return "NoSupportedProfiles"
	case 11:
		return "ProtectionLevelCouldNotBeMet"
	case 12:
		return "AccessDenied"
	case 13:
		return "InvalidCeremonyData"
	case 14:
		return "PairingCanceled"
	case 15:
		return "OperationAlreadyInProgress"
	case 16:
		return "RequiredHandlerNotRegistered"
	case 17:
		return "RejectedByHandler"
	case 18:
		return "RemoteDeviceHasAssociation"
	case 19:
		return "Failed"
	default:
		return "Unknown"
	}
}
