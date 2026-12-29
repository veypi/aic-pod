//go:build aic_desktop && windows

package nearby

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"sync"
	"syscall"
	"unsafe"

	"github.com/go-ole/go-ole"
	winrt "github.com/saltosystems/winrt-go"
	winrtble "github.com/saltosystems/winrt-go/windows/devices/bluetooth"
	"github.com/saltosystems/winrt-go/windows/foundation"
	"tinygo.org/x/bluetooth"
)

// 以下接口 IID、vtable 顺序与泛型签名校对自微软官方 Windows.Devices.Enumeration /
// Windows.Devices.Bluetooth WinMD（经 microsoft/windows-rs 与 saltosystems/winrt-go 交叉核对）。
// 保持 CGO_ENABLED=0，直接复用 tinygo 已有的 go-ole / winrt-go 依赖。
const (
	guidIBluetoothLEDevice2        = "26f062b3-7aee-4d31-baba-b1b9775f5916"
	guidIDeviceInformation2        = "f156a638-7997-48d9-a10c-269d46533f48"
	guidIDeviceInformationPairing2 = "f68612fd-0aee-4328-85cc-1c742bb1790d"
	guidIDeviceCustomPairing       = "85138c02-4ee6-4914-8370-107a39144c0e"
	guidIDevicePairingReqArgs      = "f717fc56-de6b-487f-8376-0180aca69963"

	signatureDevicePairingResult   = "rc(Windows.Devices.Enumeration.DevicePairingResult;{072b02bf-dd95-4025-9b37-de51adba37b7})"
	signatureDeviceUnpairingResult = "rc(Windows.Devices.Enumeration.DeviceUnpairingResult;{66f44ad3-79d9-444b-92cf-a92ef72571c7})"
	signatureCustomPairing         = "rc(Windows.Devices.Enumeration.DeviceInformationCustomPairing;{85138c02-4ee6-4914-8370-107a39144c0e})"
	signaturePairingRequestedArgs  = "rc(Windows.Devices.Enumeration.DevicePairingRequestedEventArgs;{f717fc56-de6b-487f-8376-0180aca69963})"

	devicePairingKindConfirmOnly uint32 = 1
)

type bleDevice2Com struct{ ole.IInspectable }

type bleDevice2Vtbl struct {
	ole.IInspectableVtbl
	DeviceInformation    uintptr
	Appearance           uintptr
	BluetoothAddressType uintptr
}

func (v *bleDevice2Com) VTable() *bleDevice2Vtbl {
	return (*bleDevice2Vtbl)(unsafe.Pointer(v.RawVTable))
}

type deviceInfo2Com struct{ ole.IInspectable }

type deviceInfo2Vtbl struct {
	ole.IInspectableVtbl
	Kind    uintptr
	Pairing uintptr
}

func (v *deviceInfo2Com) VTable() *deviceInfo2Vtbl {
	return (*deviceInfo2Vtbl)(unsafe.Pointer(v.RawVTable))
}

type devicePairingCom struct{ ole.IInspectable }

type devicePairingVtbl struct {
	ole.IInspectableVtbl
	IsPaired                     uintptr
	CanPair                      uintptr
	PairAsync                    uintptr
	PairWithProtectionLevelAsync uintptr
}

func (v *devicePairingCom) VTable() *devicePairingVtbl {
	return (*devicePairingVtbl)(unsafe.Pointer(v.RawVTable))
}

type devicePairing2Com struct{ ole.IInspectable }

type devicePairing2Vtbl struct {
	ole.IInspectableVtbl
	ProtectionLevel                         uintptr
	Custom                                  uintptr
	PairWithProtectionLevelAndSettingsAsync uintptr
	UnpairAsync                             uintptr
}

func (v *devicePairing2Com) VTable() *devicePairing2Vtbl {
	return (*devicePairing2Vtbl)(unsafe.Pointer(v.RawVTable))
}

type deviceCustomPairingCom struct{ ole.IInspectable }

type deviceCustomPairingVtbl struct {
	ole.IInspectableVtbl
	PairAsync                               uintptr
	PairWithProtectionLevelAsync            uintptr
	PairWithProtectionLevelAndSettingsAsync uintptr
	PairingRequested                        uintptr
	RemovePairingRequested                  uintptr
}

func (v *deviceCustomPairingCom) VTable() *deviceCustomPairingVtbl {
	return (*deviceCustomPairingVtbl)(unsafe.Pointer(v.RawVTable))
}

type devicePairingReqArgsCom struct{ ole.IInspectable }

type devicePairingReqArgsVtbl struct {
	ole.IInspectableVtbl
	DeviceInformation uintptr
	PairingKind       uintptr
	Pin               uintptr
	Accept            uintptr
	AcceptWithPin     uintptr
	GetDeferral       uintptr
}

func (v *devicePairingReqArgsCom) VTable() *devicePairingReqArgsVtbl {
	return (*devicePairingReqArgsVtbl)(unsafe.Pointer(v.RawVTable))
}

type devicePairResultCom struct{ ole.IInspectable }

type devicePairResultVtbl struct {
	ole.IInspectableVtbl
	Status              uintptr
	ProtectionLevelUsed uintptr
}

func (v *devicePairResultCom) VTable() *devicePairResultVtbl {
	return (*devicePairResultVtbl)(unsafe.Pointer(v.RawVTable))
}

type deviceUnpairResultCom struct{ ole.IInspectable }

type deviceUnpairResultVtbl struct {
	ole.IInspectableVtbl
	Status uintptr
}

func (v *deviceUnpairResultCom) VTable() *deviceUnpairResultVtbl {
	return (*deviceUnpairResultVtbl)(unsafe.Pointer(v.RawVTable))
}

type winBLEPairer struct{}

func newBLEPairer() blePairer { return winBLEPairer{} }

func (winBLEPairer) EnsurePaired(ctx context.Context, address bluetooth.Address) error {
	return withPairingObject(ctx, address, func(pairBase *ole.IUnknown) error {
		paired, err := pairingIsPaired(pairBase)
		if err != nil {
			return err
		}
		if paired {
			return nil
		}
		status, err := runCustomPairAsync(ctx, pairBase)
		if err != nil {
			return err
		}
		if !pairStatusOK(status) {
			return fmt.Errorf("Windows pairing returned status %d (%s); remove stale AIC ESP32 entries in system Bluetooth settings and retry", status, pairStatusLabel(status))
		}
		return nil
	})
}

func (winBLEPairer) RecoverAuth(ctx context.Context, address bluetooth.Address) error {
	return withPairingObject(ctx, address, func(pairBase *ole.IUnknown) error {
		pairingItf, err := pairBase.QueryInterface(ole.NewGUID(guidIDeviceInformationPairing2))
		if err != nil {
			return err
		}
		defer pairingItf.Release()
		pair2 := (*devicePairing2Com)(unsafe.Pointer(pairingItf))

		var unpairOp *foundation.IAsyncOperation
		hr, _, _ := syscall.SyscallN(
			pair2.VTable().UnpairAsync,
			uintptr(unsafe.Pointer(pair2)),
			uintptr(unsafe.Pointer(&unpairOp)),
		)
		if hr != 0 {
			return ole.NewError(hr)
		}
		defer unpairOp.Release()

		unpairRaw, err := awaitWinRT(ctx, unpairOp, signatureDeviceUnpairingResult)
		if err != nil {
			return err
		}
		unpairRes := (*ole.IUnknown)(unpairRaw)
		defer unpairRes.Release()
		upr := (*deviceUnpairResultCom)(unsafe.Pointer(unpairRes))
		var unpairStatus int32
		hr, _, _ = syscall.SyscallN(
			upr.VTable().Status,
			uintptr(unsafe.Pointer(upr)),
			uintptr(unsafe.Pointer(&unpairStatus)),
		)
		if hr != 0 {
			return ole.NewError(hr)
		}
		if !unpairStatusOK(unpairStatus) {
			return fmt.Errorf("Windows unpair returned status %d (0: Unpaired, 1: AlreadyUnpaired, 3: AccessDenied)", unpairStatus)
		}

		status, err := runCustomPairAsync(ctx, pairBase)
		if err != nil {
			return err
		}
		if !pairStatusOK(status) {
			return fmt.Errorf("Windows re-pair returned status %d (%s)", status, pairStatusLabel(status))
		}
		return nil
	})
}

// runCustomPairAsync 通过 Custom.PairAsync(ConfirmOnly) + PairingRequested 回调完成 Just Works 配对。
// 默认 PairAsync() 在非打包桌面进程中没有 ConfirmOnly 系统确认 UI，会立即返回 Failed(19)。
// 用户已在页面明确选择设备并点击「配置并添加」，回调里的 Accept 仅响应该次明确选择的 ConfirmOnly 请求。
func runCustomPairAsync(ctx context.Context, pairBase *ole.IUnknown) (int32, error) {
	pair2Itf, err := pairBase.QueryInterface(ole.NewGUID(guidIDeviceInformationPairing2))
	if err != nil {
		return 0, err
	}
	defer pair2Itf.Release()
	pair2 := (*devicePairing2Com)(unsafe.Pointer(pair2Itf))

	var customRaw unsafe.Pointer
	hr, _, _ := syscall.SyscallN(
		pair2.VTable().Custom,
		uintptr(unsafe.Pointer(pair2)),
		uintptr(unsafe.Pointer(&customRaw)),
	)
	if hr != 0 {
		return 0, ole.NewError(hr)
	}
	if customRaw == nil {
		return 0, errors.New("Windows DeviceInformation.Pairing.Custom returned nil")
	}
	customOwner := (*ole.IUnknown)(customRaw)
	defer customOwner.Release()

	customItf, err := customOwner.QueryInterface(ole.NewGUID(guidIDeviceCustomPairing))
	if err != nil {
		return 0, err
	}
	defer customItf.Release()
	custom := (*deviceCustomPairingCom)(unsafe.Pointer(customItf))

	delegateIID := winrt.ParameterizedInstanceGUID(
		foundation.GUIDTypedEventHandler,
		signatureCustomPairing,
		signaturePairingRequestedArgs,
	)
	handler := foundation.NewTypedEventHandler(ole.NewGUID(delegateIID), func(_ *foundation.TypedEventHandler, _, args unsafe.Pointer) {
		if args == nil {
			return
		}
		argsItf, err := (*ole.IUnknown)(args).QueryInterface(ole.NewGUID(guidIDevicePairingReqArgs))
		if err != nil {
			return
		}
		defer argsItf.Release()
		req := (*devicePairingReqArgsCom)(unsafe.Pointer(argsItf))
		var kind uint32
		hr, _, _ := syscall.SyscallN(
			req.VTable().PairingKind,
			uintptr(unsafe.Pointer(req)),
			uintptr(unsafe.Pointer(&kind)),
		)
		if hr == 0 && kind == devicePairingKindConfirmOnly {
			_, _, _ = syscall.SyscallN(req.VTable().Accept, uintptr(unsafe.Pointer(req)))
		}
	})

	var token int64
	hr, _, _ = syscall.SyscallN(
		custom.VTable().PairingRequested,
		uintptr(unsafe.Pointer(custom)),
		uintptr(unsafe.Pointer(handler)),
		uintptr(unsafe.Pointer(&token)),
	)
	if hr != 0 {
		handler.Release()
		return 0, ole.NewError(hr)
	}
	defer func() {
		// 先摘除事件注册释放 WinRT 侧引用，再释放我们持有的初始引用。
		_, _, _ = syscall.SyscallN(
			custom.VTable().RemovePairingRequested,
			uintptr(unsafe.Pointer(custom)),
			uintptr(token),
		)
		handler.Release()
	}()

	var pairOp *foundation.IAsyncOperation
	hr, _, _ = syscall.SyscallN(
		custom.VTable().PairAsync,
		uintptr(unsafe.Pointer(custom)),
		uintptr(devicePairingKindConfirmOnly),
		uintptr(unsafe.Pointer(&pairOp)),
	)
	if hr != 0 {
		return 0, ole.NewError(hr)
	}
	defer pairOp.Release()

	raw, err := awaitWinRT(ctx, pairOp, signatureDevicePairingResult)
	if err != nil {
		return 0, err
	}
	owner := (*ole.IUnknown)(raw)
	defer owner.Release()
	res := (*devicePairResultCom)(unsafe.Pointer(owner))
	var status int32
	hr, _, _ = syscall.SyscallN(
		res.VTable().Status,
		uintptr(unsafe.Pointer(res)),
		uintptr(unsafe.Pointer(&status)),
	)
	if hr != 0 {
		return 0, ole.NewError(hr)
	}
	return status, nil
}

func pairingIsPaired(pairBase *ole.IUnknown) (bool, error) {
	pair := (*devicePairingCom)(unsafe.Pointer(pairBase))
	var paired bool
	hr, _, _ := syscall.SyscallN(
		pair.VTable().IsPaired,
		uintptr(unsafe.Pointer(pair)),
		uintptr(unsafe.Pointer(&paired)),
	)
	if hr != 0 {
		return false, ole.NewError(hr)
	}
	return paired, nil
}

func withPairingObject(ctx context.Context, address bluetooth.Address, fn func(pairBase *ole.IUnknown) error) error {
	// WinRT COM 调用必须在同一已初始化 MTA 的 OS 线程上执行；Go 协程跨 channel 等待
	// 后会迁移到别的线程，因此把整段配对序列钉在一个 LockOSThread 线程上。
	done := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		if err := ole.RoInitialize(1); err != nil {
			done <- err
			return
		}
		done <- withPairingObjectOnThread(ctx, address, fn)
	}()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func withPairingObjectOnThread(ctx context.Context, address bluetooth.Address, fn func(pairBase *ole.IUnknown) error) error {
	var winAddr uint64
	for i := range address.MAC {
		winAddr |= uint64(address.MAC[i]) << (8 * i)
	}
	op, err := winrtble.BluetoothLEDeviceFromBluetoothAddressAsync(winAddr)
	if err != nil {
		return err
	}
	defer op.Release()

	bleRaw, err := awaitWinRT(ctx, op, winrtble.SignatureBluetoothLEDevice)
	if err != nil {
		return err
	}
	bleOwner := (*ole.IUnknown)(bleRaw)
	defer bleOwner.Release()

	dev2Itf, err := bleOwner.QueryInterface(ole.NewGUID(guidIBluetoothLEDevice2))
	if err != nil {
		return err
	}
	defer dev2Itf.Release()
	dev2 := (*bleDevice2Com)(unsafe.Pointer(dev2Itf))

	var infoRaw unsafe.Pointer
	hr, _, _ := syscall.SyscallN(
		dev2.VTable().DeviceInformation,
		uintptr(unsafe.Pointer(dev2)),
		uintptr(unsafe.Pointer(&infoRaw)),
	)
	if hr != 0 {
		return ole.NewError(hr)
	}
	if infoRaw == nil {
		return errors.New("Windows BluetoothLEDevice.DeviceInformation returned nil")
	}
	infoOwner := (*ole.IUnknown)(infoRaw)
	defer infoOwner.Release()

	pairBase, err := pairingCOMFromInfo(infoOwner)
	if err != nil {
		return err
	}
	defer pairBase.Release()
	return fn(pairBase)
}

func pairingCOMFromInfo(infoOwner *ole.IUnknown) (*ole.IUnknown, error) {
	info2Itf, err := infoOwner.QueryInterface(ole.NewGUID(guidIDeviceInformation2))
	if err != nil {
		return nil, err
	}
	defer info2Itf.Release()
	info2 := (*deviceInfo2Com)(unsafe.Pointer(info2Itf))

	var pairRaw unsafe.Pointer
	hr, _, _ := syscall.SyscallN(
		info2.VTable().Pairing,
		uintptr(unsafe.Pointer(info2)),
		uintptr(unsafe.Pointer(&pairRaw)),
	)
	if hr != 0 {
		return nil, ole.NewError(hr)
	}
	if pairRaw == nil {
		return nil, errors.New("Windows DeviceInformation.Pairing returned nil")
	}
	return (*ole.IUnknown)(pairRaw), nil
}

// awaitWinRT 等待 IAsyncOperation<T> 完成并返回引用类型结果（调用方持有返回的 1 个 COM 引用）。
// 超时/取消时不提前释放 handler：WinRT 在 Cancel 后仍会回调并释放自身引用，提前释放会造成悬垂回调。
func awaitWinRT(ctx context.Context, op *foundation.IAsyncOperation, resultSignature string) (unsafe.Pointer, error) {
	iid := winrt.ParameterizedInstanceGUID(foundation.GUIDAsyncOperationCompletedHandler, resultSignature)
	done := make(chan struct{})
	var once sync.Once
	var cbStatus foundation.AsyncStatus
	handler := foundation.NewAsyncOperationCompletedHandler(ole.NewGUID(iid), func(_ *foundation.AsyncOperationCompletedHandler, _ *foundation.IAsyncOperation, status foundation.AsyncStatus) {
		once.Do(func() {
			cbStatus = status
			close(done)
		})
	})
	releaseHandler := false
	defer func() {
		if releaseHandler {
			handler.Release()
		}
	}()

	if err := op.SetCompleted(handler); err != nil {
		releaseHandler = true
		return nil, err
	}

	infoItf, err := op.QueryInterface(ole.NewGUID(foundation.GUIDIAsyncInfo))
	if err != nil {
		return nil, err
	}
	defer infoItf.Release()
	info := (*foundation.IAsyncInfo)(unsafe.Pointer(infoItf))

	select {
	case <-done:
		releaseHandler = true
	case <-ctx.Done():
		_ = info.Cancel()
		return nil, ctx.Err()
	}

	if cbStatus != foundation.AsyncStatusCompleted {
		if hr, hrErr := info.GetErrorCode(); hrErr == nil && hr.Value != 0 {
			rawHR := uint32(hr.Value)
			if (rawHR>>16)&0x1FFF == 0x65 {
				return nil, fmt.Errorf("Bluetooth ATT error (code 0x%04X)", rawHR&0xFFFF)
			}
			return nil, fmt.Errorf("WinRT async operation failed with status %d (HRESULT 0x%08X)", cbStatus, rawHR)
		}
		return nil, fmt.Errorf("WinRT async operation failed with status %d", cbStatus)
	}

	res, err := op.GetResults()
	if err != nil {
		return nil, err
	}
	if res == nil {
		return nil, errors.New("WinRT async operation returned nil result")
	}
	return res, nil
}
