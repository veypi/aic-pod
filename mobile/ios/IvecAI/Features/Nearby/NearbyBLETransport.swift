//
//  NearbyBLETransport.swift
//  aic-pod · mobile/ios
//
//  CoreBluetooth 实现近场外层配置协议 aic_nearby/1：一个 service、command 写入与 response 通知。
//  每个 BLEChannel 独立持有自己的 GATT、写入与分片状态，通道之间互不取消。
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
    private var stateTimeout: Task<Void, Never>?
    private var scanContinuation: CheckedContinuation<[NearbyDiscoveredDevice], Error>?
    private var openContinuation: CheckedContinuation<NearbyConfiguringChannel, Error>?
    private var openTimeout: Task<Void, Never>?
    private var openPeripheral: CBPeripheral?
    private var channels: [UUID: BLEChannel] = [:]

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
        if let existing = channels[id] {
            return existing
        }
        let channel = BLEChannel(transport: self, peripheral: peripheral)
        channels[id] = channel
        openPeripheral = peripheral
        peripheral.delegate = self
        return try await withCheckedThrowingContinuation { continuation in
            openContinuation = continuation
            openTimeout = Task { @MainActor [weak self] in
                try? await Task.sleep(nanoseconds: 15_000_000_000)
                guard let self, !Task.isCancelled else { return }
                self.failOpen(peripheral, NearbyError.unavailable("nearby BLE connection timed out"))
                self.central.cancelPeripheralConnection(peripheral)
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
        var commandCharacteristic: CBCharacteristic?
        var responseCharacteristic: CBCharacteristic?

        private var exchangeBusy = false
        private var writeContinuation: CheckedContinuation<Void, Error>?
        private var writeTimeout: Task<Void, Never>?
        private var responseContinuations: [UInt16: CheckedContinuation<[String: Any], Error>] = [:]
        private var responseTimeouts: [UInt16: Task<Void, Never>] = [:]
        private var responseAssembler = NearbyFrameAssembler()
        private var nextMessageID: UInt16 = 1

        init(transport: NearbyBLETransport, peripheral: CBPeripheral) {
            self.transport = transport
            self.peripheral = peripheral
        }

        func exchange(_ request: [String: Any]) async throws -> [String: Any] {
            guard !exchangeBusy else {
                throw NearbyError.unavailable("another exchange is already active on this BLE channel")
            }
            exchangeBusy = true
            defer { exchangeBusy = false }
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
                            try await self.write(frame)
                        }
                    } catch {
                        guard let self, let pending = self.responseContinuations.removeValue(forKey: id) else { return }
                        self.responseTimeouts.removeValue(forKey: id)?.cancel()
                        pending.resume(throwing: error)
                    }
                }
            }
        }

        private func write(_ data: Data) async throws {
            guard let commandCharacteristic else {
                throw NearbyError.unavailable("nearby command characteristic is missing")
            }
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

        func close() {
            transport?.close(channel: self)
        }

        func didWrite(error: Error?) {
            writeTimeout?.cancel()
            writeTimeout = nil
            guard let pending = writeContinuation else { return }
            writeContinuation = nil
            if let error { pending.resume(throwing: error) } else { pending.resume() }
        }

        func didUpdateValue(_ characteristic: CBCharacteristic, error: Error?) {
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

        func failPending(with error: Error) {
            writeTimeout?.cancel()
            writeTimeout = nil
            writeContinuation?.resume(throwing: error)
            writeContinuation = nil
            for timer in responseTimeouts.values { timer.cancel() }
            responseTimeouts.removeAll()
            let responses = responseContinuations
            responseContinuations.removeAll()
            for continuation in responses.values { continuation.resume(throwing: error) }
            responseAssembler.reset()
        }
    }

    private func close(channel: BLEChannel) {
        let id = channel.peripheral.identifier
        if channels[id] === channel {
            channels.removeValue(forKey: id)
        }
        if openPeripheral?.identifier == id {
            failOpen(channel.peripheral, NearbyError.unavailable("nearby BLE channel closed"))
        }
        channel.failPending(with: NearbyError.unavailable("nearby BLE channel closed"))
        if channel.peripheral.state != .disconnected {
            central.cancelPeripheralConnection(channel.peripheral)
        }
    }

    private func failOpen(_ peripheral: CBPeripheral, _ error: Error) {
        guard openPeripheral?.identifier == peripheral.identifier else { return }
        openTimeout?.cancel()
        openTimeout = nil
        openPeripheral = nil
        channels.removeValue(forKey: peripheral.identifier)?.failPending(with: error)
        let pending = openContinuation
        openContinuation = nil
        pending?.resume(throwing: error)
    }

    private func failAll(with error: Error) {
        stateTimeout?.cancel()
        stateContinuation?.resume(throwing: error)
        stateContinuation = nil
        scanContinuation?.resume(throwing: error)
        scanContinuation = nil
        if let peripheral = openPeripheral {
            failOpen(peripheral, error)
        }
        let current = channels
        channels.removeAll()
        for channel in current.values { channel.failPending(with: error) }
    }

    // MARK: CoreBluetooth delegates（统一回到 MainActor，再按 peripheral 路由）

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
        Task { @MainActor in self.failOpen(peripheral, error ?? NearbyError.unavailable("nearby BLE connection failed")) }
    }
    nonisolated func centralManager(_ central: CBCentralManager, didDisconnectPeripheral peripheral: CBPeripheral, error: Error?) {
        Task { @MainActor in
            let reason = error ?? NearbyError.unavailable("nearby BLE peripheral disconnected")
            if let channel = self.channels[peripheral.identifier] {
                self.close(channel: channel)
            } else {
                self.failOpen(peripheral, reason)
            }
        }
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
        Task { @MainActor in self.channels[peripheral.identifier]?.didWrite(error: error) }
    }
    nonisolated func peripheral(_ peripheral: CBPeripheral, didUpdateValueFor characteristic: CBCharacteristic, error: Error?) {
        Task { @MainActor in self.channels[peripheral.identifier]?.didUpdateValue(characteristic, error: error) }
    }

    private func didUpdateState(_ central: CBCentralManager) {
        stateTimeout?.cancel()
        if central.state == .poweredOn {
            stateContinuation?.resume()
            stateContinuation = nil
        } else if central.state == .poweredOff || central.state == .unauthorized || central.state == .unsupported {
            failAll(with: NearbyError.unavailable("Bluetooth is unavailable"))
        }
    }

    private func didDiscover(_ peripheral: CBPeripheral, advertisementData: [String: Any]) {
        discovered[peripheral.identifier] = peripheral
        discoveryNames[peripheral.identifier] = advertisementData[CBAdvertisementDataLocalNameKey] as? String ?? peripheral.name
    }

    private func didDiscoverServices(_ peripheral: CBPeripheral, error: Error?) {
        if let error {
            failOpen(peripheral, error)
            return
        }
        guard let service = peripheral.services?.first(where: { $0.uuid == nearbyServiceUUID }) else {
            failOpen(peripheral, NearbyError.unavailable("nearby GATT service was not found"))
            return
        }
        peripheral.discoverCharacteristics([nearbyCommandUUID, nearbyResponseUUID], for: service)
    }

    private func didDiscoverCharacteristics(_ peripheral: CBPeripheral, service: CBService, error: Error?) {
        if let error {
            failOpen(peripheral, error)
            return
        }
        guard let channel = channels[peripheral.identifier] else { return }
        channel.commandCharacteristic = service.characteristics?.first(where: { $0.uuid == nearbyCommandUUID })
        channel.responseCharacteristic = service.characteristics?.first(where: { $0.uuid == nearbyResponseUUID })
        guard channel.commandCharacteristic != nil, let responseCharacteristic = channel.responseCharacteristic else {
            failOpen(peripheral, NearbyError.unavailable("nearby GATT characteristics are incomplete"))
            return
        }
        peripheral.setNotifyValue(true, for: responseCharacteristic)
    }

    private func didUpdateNotification(_ peripheral: CBPeripheral, characteristic: CBCharacteristic, error: Error?) {
        guard characteristic.uuid == nearbyResponseUUID else { return }
        if let error {
            failOpen(peripheral, error)
            return
        }
        guard characteristic.isNotifying, openPeripheral?.identifier == peripheral.identifier,
              let channel = channels[peripheral.identifier], let pending = openContinuation else { return }
        openTimeout?.cancel()
        openTimeout = nil
        openPeripheral = nil
        openContinuation = nil
        pending.resume(returning: channel)
    }
}
