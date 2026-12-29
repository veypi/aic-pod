//
//  NearbyFraming.swift
//  aic-pod · mobile/ios
//
//  aic_nearby/1 外层配置通道 BLE 分片：8 字节头 + JSON payload。
//  头 = version(1) / reserved(1) / message_id(2) / offset(2) / total(2)，整数均大端。
//

import Foundation

enum NearbyWireError: LocalizedError {
    case invalidFrame(String)
    case invalidMessage(String)

    var errorDescription: String? {
        switch self {
        case let .invalidFrame(message), let .invalidMessage(message): return message
        }
    }
}

struct NearbyFrame: Equatable {
    static let headerSize = 8
    static let version: UInt8 = 1

    var messageID: UInt16
    var offset: Int
    var total: Int
    var payload: Data

    func encode(maxPacketSize: Int? = nil) throws -> Data {
        guard total >= 0, total <= Int(UInt16.max), offset >= 0, offset <= total,
              offset + payload.count <= total else {
            throw NearbyWireError.invalidFrame("nearby frame bounds are invalid")
        }
        var data = Data(count: Self.headerSize)
        data[0] = Self.version
        data[1] = 0
        data[2] = UInt8(messageID >> 8)
        data[3] = UInt8(messageID & 0xff)
        data[4] = UInt8(offset >> 8)
        data[5] = UInt8(offset & 0xff)
        data[6] = UInt8(total >> 8)
        data[7] = UInt8(total & 0xff)
        data.append(payload)
        if let maxPacketSize, data.count > maxPacketSize {
            throw NearbyWireError.invalidFrame("nearby frame exceeds the negotiated packet size")
        }
        return data
    }

    static func decode(_ data: Data) throws -> NearbyFrame {
        guard data.count >= headerSize, data[0] == version, data[1] == 0 else {
            throw NearbyWireError.invalidFrame("invalid nearby frame header")
        }
        let messageID = UInt16(data[2]) << 8 | UInt16(data[3])
        let offset = Int(data[4]) << 8 | Int(data[5])
        let total = Int(data[6]) << 8 | Int(data[7])
        let payload = data.subdata(in: headerSize..<data.count)
        guard total > 0, offset < total, offset + payload.count <= total else {
            throw NearbyWireError.invalidFrame("invalid nearby frame payload bounds")
        }
        if offset + payload.count < total, offset + payload.count > Int(UInt16.max) {
            throw NearbyWireError.invalidFrame("invalid nearby frame boundary")
        }
        return NearbyFrame(messageID: messageID, offset: offset, total: total, payload: payload)
    }

    static func fragment(messageID: UInt16, message: Data, maxPacketSize: Int) throws -> [Data] {
        guard !message.isEmpty, message.count <= Int(UInt16.max), maxPacketSize > headerSize else {
            throw NearbyWireError.invalidMessage("nearby message or packet size is invalid")
        }
        let capacity = maxPacketSize - headerSize
        var frames: [Data] = []
        var offset = 0
        while offset < message.count {
            let end = min(message.count, offset + capacity)
            let frame = NearbyFrame(
                messageID: messageID,
                offset: offset,
                total: message.count,
                payload: message.subdata(in: offset..<end)
            )
            frames.append(try frame.encode(maxPacketSize: maxPacketSize))
            offset = end
        }
        return frames
    }
}

struct NearbyFrameAssembler {
    private var messageID: UInt16?
    private var expectedOffset = 0
    private var buffer = Data()

    mutating func reset() {
        messageID = nil
        expectedOffset = 0
        buffer.removeAll(keepingCapacity: false)
    }

    /// 返回完整消息；非末尾分片返回 nil。只接受同一 message_id 的连续分片。
    mutating func push(_ frame: NearbyFrame) throws -> Data? {
        if frame.offset == 0 {
            reset()
            messageID = frame.messageID
        }
        guard messageID == frame.messageID, frame.offset == expectedOffset else {
            reset()
            throw NearbyWireError.invalidFrame("nearby frame arrived out of order")
        }
        buffer.append(frame.payload)
        expectedOffset += frame.payload.count
        guard expectedOffset <= frame.total else {
            reset()
            throw NearbyWireError.invalidFrame("nearby message exceeds declared size")
        }
        if expectedOffset == frame.total {
            let result = buffer
            reset()
            return result
        }
        return nil
    }
}
