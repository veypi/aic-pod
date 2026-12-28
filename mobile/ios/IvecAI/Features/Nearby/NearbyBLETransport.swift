//
//  NearbyBLETransport.swift
//  aic-pod · mobile/ios
//
//  CoreBluetooth 实现 hosts_nearby/1：一个 service、command 写入与 response 通知。
//  大 JSON 使用 NearbyFraming 分片，配置凭证不会受单包 ATT MTU 限制。
//

@preconcurrency import CoreBluetooth
import Foundation

private let nearbyServiceUUID = CBUUID(string: "A1C00001-0000-4000-8000-000000000001")
private let nearbyCommandUUID = CBUUID(string: "A1C00002-0000-4000-8000-000000000002")
private let nearbyResponseUUID = CBUUID(string: "A1C00003-0000-4000-8000-000000000003")

@MainActor
final class NearbyBLETransport: NSObject, NearbyConfiguringTransport, CBCentralManagerDelegate, CBPeripheralDelegate {
    private lazy var central = CBCentralManager(delegate: self, queue: nil)
    private var discovered: [UUID: CBPeripheral] = [:]
    private var discoveryNames: [UUID: String] = [:]
    private var busy = false

    private var stateContinuation: CheckedContinuation<Void, Error>?
    private var scanContinuation: CheckedContinuation<[NearbyDiscoveredDevice], Error>?
    private var openContinuation: CheckedContinuation<NearbyConfiguringChannel, Error>?
    private var writeContinuation: CheckedContinuation<Void, Error>?
    private var responseContinuations: [UInt16: CheckedContinuation<[String: Any], Error>] = [:]
    private var stateTimeout: Task<Void, Never>?
    private var openTimeout: Task<Void, Never>?
    private var writeTimeout: Task<Void, Never>?
    private var responseTimeouts: [UInt16: Task<Void, Never>] = [:]
    private var responseAssembler = NearbyFrameAssembler()
    private var nextMessageID: UInt16 = 1
    private var activePeripheral: CBPeripheral?
    private var commandCharacteristic: CBCharacteristic?
    private var responseCharacteristic: CBCharacteristic?

    func scan(timeout: TimeInterval) async throws -> [NearbyDiscoveredDevice] {
        try beginOperation()
        defer { busy = false }
        try await ensurePoweredOn()
        discovered.removeAll()
        discoveryNames.removeAll()
        return try await withCheckedThrowingContinuation { continuation in
            scanContinuation = continuation
            central.scanForPeripherals(withServices: [nearbyServiceUUID], options: [
                CBCentralManagerScanOptionAllowDuplicatesKey: false,
            ])
            Task { @MainActor [weak self] in
                try? await Task.sleep(nanoseconds: UInt64(max(1, min(timeout, 30)) * 1_000_000_000))
                guard let self, let pending = self.scanContinuation else { return }
                self.scanContinuation = nil
                self.central.stopScan()
                let devices = self.discovered.map { id, peripheral in
                    NearbyDiscoveredDevice(
                        discoveryID: id.uuidString,
                        transport: "ble",
                        deviceUUID: "",
                        name: self.discoveryNames[id] ?? peripheral.name ?? "AIC Device"
                    )
                }.sorted { $0.discoveryID < $1.discoveryID }
                pending.resume(returning: devices)
            }
        }
    }

    func open(_ device: NearbyDiscoveredDevice) async throws -> NearbyConfiguringChannel {
        try beginOperation()
        defer { busy = false }
        try await ensurePoweredOn()
        guard let id = UUID(uuidString: device.discoveryID),
              let peripheral = discovered[id] ?? central.retrievePeripherals(withIdentifiers: [id]).first else {
            throw NearbyError.unavailable("nearby BLE peripheral is no longer available")
        }
        activePeripheral = peripheral
        peripheral.delegate = self
        return try await withCheckedThrowingContinuation { continuation in
            openContinuation = continuation
            openTimeout = Task { @MainActor [weak self] in
                try? await Task.sleep(nanoseconds: 15_000_000_000)
                guard let self, !Task.isCancelled, let pending = self.openContinuation else { return }
                self.openContinuation = nil
                self.central.cancelPeripheralConnection(peripheral)
                pending.resume(throwing: NearbyError.unavailable("nearby BLE connection timed out"))
            }
            if peripheral.state == .connected {
                peripheral.discoverServices([nearbyServiceUUID])
            } else {
                central.connect(peripheral, options: nil)
            }
        }
    }

    private func beginOperation() throws {
        guard !busy else { throw NearbyError.unavailable("another nearby operation is already active") }
        busy = true
    }

    private func ensurePoweredOn() async throws {
        switch central.state {
        case .poweredOn: return
        case .poweredOff: throw NearbyError.unavailable("Bluetooth is turned off")
        case .unauthorized: throw NearbyError.unavailable("Bluetooth permission was not granted")
        case .unsupported: throw NearbyError.unavailable("Bluetooth Low Energy is unsupported")
        case .resetting, .unknown: break
        @unknown default: break
        }
        try await withCheckedThrowingContinuation { continuation in
            stateContinuation = continuation
            stateTimeout = Task { @MainActor [weak self] in
                try? await Task.sleep(nanoseconds: 10_000_000_000)
                guard let self, !Task.isCancelled, let pending = self.stateContinuation else { return }
                self.stateContinuation = nil
                pending.resume(throwing: NearbyError.unavailable("Bluetooth state request timed out"))
            }
        }
    }

    @MainActor
    private final class BLEChannel: NearbyConfiguringChannel {
        weak var transport: NearbyBLETransport?
        let peripheral: CBPeripheral

        init(transport: NearbyBLETransport, peripheral: CBPeripheral) {
            self.transport = transport
            self.peripheral = peripheral
        }

        func exchange(_ request: [String: Any]) async throws -> [String: Any] {
            guard let transport else { throw NearbyError.unavailable("nearby BLE transport was released") }
            return try await transport.exchange(request, peripheral: peripheral)
        }

        func close() {
            transport?.close(peripheral: peripheral)
        }
    }

    private func exchange(_ request: [String: Any], peripheral: CBPeripheral) async throws -> [String: Any] {
        guard peripheral.state == .connected, commandCharacteristic != nil, responseCharacteristic != nil else {
            throw NearbyError.unavailable("nearby BLE channel is not connected")
        }
        let message = try JSONSerialization.data(withJSONObject: request)
        let packetSize = peripheral.maximumWriteValueLength(for: .withResponse)
        let id = nextMessageID
        nextMessageID = nextMessageID == UInt16.max ? 1 : nextMessageID + 1
        let frames = try NearbyFrame.fragment(messageID: id, message: message, maxPacketSize: packetSize)
        return try await withCheckedThrowingContinuation { continuation in
            responseContinuations[id] = continuation
            responseTimeouts[id] = Task { @MainActor [weak self] in
                try? await Task.sleep(nanoseconds: 30_000_000_000)
                guard let self, !Task.isCancelled, let pending = self.responseContinuations.removeValue(forKey: id) else { return }
                self.responseTimeouts.removeValue(forKey: id)
                pending.resume(throwing: NearbyError.unavailable("nearby BLE response timed out"))
            }
            Task { @MainActor [weak self] in
                do {
                    guard let self else { throw NearbyError.unavailable("nearby BLE transport was released") }
                    for frame in frames {
                        try await self.write(frame, peripheral: peripheral)
                    }
                } catch {
                    guard let self, let pending = self.responseContinuations.removeValue(forKey: id) else { return }
                    self.responseTimeouts.removeValue(forKey: id)?.cancel()
                    pending.resume(throwing: error)
                }
            }
        }
    }

    private func write(_ data: Data, peripheral: CBPeripheral) async throws {
        guard let commandCharacteristic else { throw NearbyError.unavailable("nearby command characteristic is missing") }
        try await withCheckedThrowingContinuation { continuation in
            writeContinuation = continuation
            writeTimeout = Task { @MainActor [weak self] in
                try? await Task.sleep(nanoseconds: 10_000_000_000)
                guard let self, !Task.isCancelled, let pending = self.writeContinuation else { return }
                self.writeContinuation = nil
                pending.resume(throwing: NearbyError.unavailable("nearby BLE write timed out"))
            }
            peripheral.writeValue(data, for: commandCharacteristic, type: .withResponse)
        }
    }

    private func close(peripheral: CBPeripheral) {
        if peripheral.state != .disconnected {
            central.cancelPeripheralConnection(peripheral)
        }
        failPending(with: NearbyError.unavailable("nearby BLE channel closed"))
    }

    private func failPending(with error: Error) {
        stateTimeout?.cancel()
        openTimeout?.cancel()
        writeTimeout?.cancel()
        stateContinuation?.resume(throwing: error)
        stateContinuation = nil
        scanContinuation?.resume(throwing: error)
        scanContinuation = nil
        openContinuation?.resume(throwing: error)
        openContinuation = nil
        writeContinuation?.resume(throwing: error)
        writeContinuation = nil
        let responses = responseContinuations
        responseContinuations.removeAll()
        for timer in responseTimeouts.values { timer.cancel() }
        responseTimeouts.removeAll()
        for continuation in responses.values { continuation.resume(throwing: error) }
        responseAssembler.reset()
    }

    // MARK: CoreBluetooth delegates（统一回到 MainActor，避免 continuation 跨线程竞争）

    nonisolated func centralManagerDidUpdateState(_ central: CBCentralManager) {
        Task { @MainActor in self.didUpdateState(central) }
    }
    nonisolated func centralManager(_ central: CBCentralManager, didDiscover peripheral: CBPeripheral,
                                    advertisementData: [String: Any], rssi RSSI: NSNumber) {
        Task { @MainActor in self.didDiscover(peripheral, advertisementData: advertisementData) }
    }
    nonisolated func centralManager(_ central: CBCentralManager, didConnect peripheral: CBPeripheral) {
        Task { @MainActor in peripheral.discoverServices([nearbyServiceUUID]) }
    }
    nonisolated func centralManager(_ central: CBCentralManager, didFailToConnect peripheral: CBPeripheral, error: Error?) {
        Task { @MainActor in self.didFailToConnect(error) }
    }
    nonisolated func centralManager(_ central: CBCentralManager, didDisconnectPeripheral peripheral: CBPeripheral, error: Error?) {
        Task { @MainActor in self.failPending(with: error ?? NearbyError.unavailable("nearby BLE peripheral disconnected")) }
    }
    nonisolated func peripheral(_ peripheral: CBPeripheral, didDiscoverServices error: Error?) {
        Task { @MainActor in self.didDiscoverServices(peripheral, error: error) }
    }
    nonisolated func peripheral(_ peripheral: CBPeripheral, didDiscoverCharacteristicsFor service: CBService, error: Error?) {
        Task { @MainActor in self.didDiscoverCharacteristics(peripheral, service: service, error: error) }
    }
    nonisolated func peripheral(_ peripheral: CBPeripheral, didUpdateNotificationStateFor characteristic: CBCharacteristic, error: Error?) {
        Task { @MainActor in self.didUpdateNotification(peripheral, characteristic: characteristic, error: error) }
    }
    nonisolated func peripheral(_ peripheral: CBPeripheral, didWriteValueFor characteristic: CBCharacteristic, error: Error?) {
        Task { @MainActor in self.didWrite(error: error) }
    }
    nonisolated func peripheral(_ peripheral: CBPeripheral, didUpdateValueFor characteristic: CBCharacteristic, error: Error?) {
        Task { @MainActor in self.didUpdateValue(characteristic, error: error) }
    }

    private func didUpdateState(_ central: CBCentralManager) {
        stateTimeout?.cancel()
        if central.state == .poweredOn {
            stateContinuation?.resume()
            stateContinuation = nil
        } else if central.state == .poweredOff || central.state == .unauthorized || central.state == .unsupported {
            stateContinuation?.resume(throwing: NearbyError.unavailable("Bluetooth is unavailable"))
            stateContinuation = nil
            failPending(with: NearbyError.unavailable("Bluetooth is unavailable"))
        }
    }
    private func didDiscover(_ peripheral: CBPeripheral, advertisementData: [String: Any]) {
        discovered[peripheral.identifier] = peripheral
        discoveryNames[peripheral.identifier] = advertisementData[CBAdvertisementDataLocalNameKey] as? String ?? peripheral.name ?? "AIC Device"
    }
    private func didFailToConnect(_ error: Error?) {
        openTimeout?.cancel()
        openContinuation?.resume(throwing: error ?? NearbyError.unavailable("nearby BLE connection failed"))
        openContinuation = nil
    }
    private func didDiscoverServices(_ peripheral: CBPeripheral, error: Error?) {
        if let error {
            openTimeout?.cancel()
            openContinuation?.resume(throwing: error)
            openContinuation = nil
            return
        }
        guard let service = peripheral.services?.first(where: { $0.uuid == nearbyServiceUUID }) else {
            openTimeout?.cancel()
            openContinuation?.resume(throwing: NearbyError.unavailable("nearby GATT service was not found"))
            openContinuation = nil
            return
        }
        peripheral.discoverCharacteristics([nearbyCommandUUID, nearbyResponseUUID], for: service)
    }
    private func didDiscoverCharacteristics(_ peripheral: CBPeripheral, service: CBService, error: Error?) {
        if let error {
            openTimeout?.cancel()
            openContinuation?.resume(throwing: error)
            openContinuation = nil
            return
        }
        commandCharacteristic = service.characteristics?.first(where: { $0.uuid == nearbyCommandUUID })
        responseCharacteristic = service.characteristics?.first(where: { $0.uuid == nearbyResponseUUID })
        guard commandCharacteristic != nil, let responseCharacteristic else {
            openTimeout?.cancel()
            openContinuation?.resume(throwing: NearbyError.unavailable("nearby GATT characteristics are incomplete"))
            openContinuation = nil
            return
        }
        peripheral.setNotifyValue(true, for: responseCharacteristic)
    }
    private func didUpdateNotification(_ peripheral: CBPeripheral, characteristic: CBCharacteristic, error: Error?) {
        guard characteristic.uuid == nearbyResponseUUID else { return }
        openTimeout?.cancel()
        if let error {
            openContinuation?.resume(throwing: error)
            openContinuation = nil
            return
        }
        if characteristic.isNotifying, let pending = openContinuation {
            openContinuation = nil
            pending.resume(returning: BLEChannel(transport: self, peripheral: peripheral))
        }
    }
    private func didWrite(error: Error?) {
        writeTimeout?.cancel()
        guard let pending = writeContinuation else { return }
        writeContinuation = nil
        if let error { pending.resume(throwing: error) } else { pending.resume() }
    }
    private func didUpdateValue(_ characteristic: CBCharacteristic, error: Error?) {
        guard characteristic.uuid == nearbyResponseUUID, let value = characteristic.value else { return }
        if let error {
            failPending(with: error)
            return
        }
        do {
            let frame = try NearbyFrame.decode(value)
            guard let message = try responseAssembler.push(frame) else { return }
            guard let object = try JSONSerialization.jsonObject(with: message) as? [String: Any] else {
                throw NearbyError.invalidResponse("nearby BLE response is not a JSON object")
            }
            if let pending = responseContinuations.removeValue(forKey: frame.messageID) {
                responseTimeouts.removeValue(forKey: frame.messageID)?.cancel()
                pending.resume(returning: object)
            }
        } catch {
            failPending(with: error)
        }
    }
}
