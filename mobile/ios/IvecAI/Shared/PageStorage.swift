//
//  PageStorage.swift
//  aic-pod · mobile/ios
//
//  /fs/page 的原生存储根：App 沙盒 Application Support/page_storage。
//  不按服务器或账号分目录；网页只能访问这个专用根内的逻辑路径。
//

import Foundation

final class PageStorage {
    static let chunkSize = 256 * 1024

    private let root: URL
    private let files: FileManager
    private var writes: [String: WriteSession] = [:]

    private struct WriteSession {
        let handle: FileHandle
        let target: URL
        let temporary: URL
    }

    init(root: URL? = nil, files: FileManager = .default) {
        self.files = files
        self.root = root ?? files.urls(for: .applicationSupportDirectory, in: .userDomainMask)[0]
            .appendingPathComponent("page_storage", isDirectory: true)
    }

    private func ensureRoot() throws {
        try files.createDirectory(at: root, withIntermediateDirectories: true)
    }

    private func target(_ logical: String) throws -> URL {
        guard logical.hasPrefix("/"), !logical.contains("\0") else {
            throw PageStorageError.invalidPath
        }
        let parts = logical.split(separator: "/", omittingEmptySubsequences: true).map(String.init)
        guard !parts.contains(where: { $0 == "." || $0 == ".." }) else {
            throw PageStorageError.invalidPath
        }
        var url = root
        for part in parts { url.appendPathComponent(part, isDirectory: false) }
        guard inside(url.path, root: root.path) else { throw PageStorageError.invalidPath }
        return url
    }

    private func inside(_ path: String, root base: String) -> Bool {
        path == base || path.hasPrefix(base.hasSuffix("/") ? base : base + "/")
    }

    private func realExisting(_ url: URL) throws -> URL {
        try ensureRoot()
        let realRoot = root.resolvingSymlinksInPath()
        let real = url.resolvingSymlinksInPath()
        guard inside(real.path, root: realRoot.path) else { throw PageStorageError.invalidPath }
        return real
    }

    private func ensureDirectory(_ url: URL) throws {
        guard inside(url.path, root: root.path) else { throw PageStorageError.invalidPath }
        try ensureRoot()
        let relative = String(url.path.dropFirst(root.path.count))
        var current = root
        for part in relative.split(separator: "/").map(String.init) {
            current.appendPathComponent(part, isDirectory: true)
            if files.fileExists(atPath: current.path) {
                _ = try realExisting(current)
                let values = try current.resourceValues(forKeys: [.isDirectoryKey])
                guard values.isDirectory == true else { throw PageStorageError.notDirectory }
            } else {
                try files.createDirectory(at: current, withIntermediateDirectories: false)
            }
        }
    }

    private func statOne(_ url: URL) throws -> [String: Any] {
        guard files.fileExists(atPath: url.path) else { return ["kind": "none"] }
        let real = try realExisting(url)
        let attributes = try files.attributesOfItem(atPath: real.path)
        if attributes[.type] as? FileAttributeType == .typeDirectory {
            return ["kind": "directory", "size": 0, "mtime": 0]
        }
        guard attributes[.type] as? FileAttributeType == .typeRegular else {
            return ["kind": "none"]
        }
        let modified = attributes[.modificationDate] as? Date
        return [
            "kind": "file",
            "size": (attributes[.size] as? NSNumber)?.intValue ?? 0,
            "mtime": Int(((modified?.timeIntervalSince1970 ?? 0) * 1000).rounded()),
        ]
    }

    func stat(path: String) throws -> [String: Any] {
        try statOne(target(path))
    }

    func list(path: String) throws -> [String: Any] {
        let url = try target(path)
        _ = try realExisting(url)
        let children = try files.contentsOfDirectory(
            at: url,
            includingPropertiesForKeys: nil,
            options: []
        )
        var items: [[String: Any]] = []
        for child in children {
            var item = try statOne(child)
            guard let kind = item["kind"] as? String, kind == "file" || kind == "directory" else { continue }
            item["name"] = child.lastPathComponent
            items.append(item)
        }
        return ["items": items]
    }

    func mkdir(path: String) throws -> [String: Any] {
        try ensureDirectory(target(path))
        return ["ok": true]
    }

    func createFile(path: String) throws -> [String: Any] {
        let url = try target(path)
        try ensureDirectory(url.deletingLastPathComponent())
        let current = try statOne(url)
        guard current["kind"] as? String != "directory" else { throw PageStorageError.isDirectory }
        if current["kind"] as? String == "none", !files.createFile(atPath: url.path, contents: Data()) {
            throw PageStorageError.writeFailed
        }
        return ["ok": true]
    }

    func remove(path: String) throws -> [String: Any] {
        let url = try target(path)
        guard url.path != root.path else { throw PageStorageError.invalidPath }
        let current = try statOne(url)
        if current["kind"] as? String == "directory" {
            let children = try files.contentsOfDirectory(atPath: url.path)
            guard children.isEmpty else { throw PageStorageError.directoryNotEmpty }
        }
        try files.removeItem(at: url)
        return ["ok": true]
    }

    func readChunk(path: String, offset: Int, length: Int) throws -> [String: Any] {
        let url = try target(path)
        _ = try realExisting(url)
        let handle = try FileHandle(forReadingFrom: url)
        defer { try? handle.close() }
        let attributes = try files.attributesOfItem(atPath: url.path)
        let size = (attributes[.size] as? NSNumber)?.intValue ?? 0
        let start = max(0, min(offset, size))
        let count = max(1, min(Self.chunkSize, length))
        try handle.seek(toOffset: UInt64(start))
        let data = try handle.read(upToCount: min(count, size - start)) ?? Data()
        let modified = attributes[.modificationDate] as? Date
        return [
            "data": data.base64EncodedString(),
            "size": size,
            "mtime": Int(((modified?.timeIntervalSince1970 ?? 0) * 1000).rounded()),
        ]
    }

    func beginWrite(path: String) throws -> [String: Any] {
        let url = try target(path)
        let parent = url.deletingLastPathComponent()
        try ensureDirectory(parent)
        let id = UUID().uuidString
        let temporary = parent.appendingPathComponent(".\(url.lastPathComponent).\(id).tmp")
        guard files.createFile(atPath: temporary.path, contents: Data()) else {
            throw PageStorageError.writeFailed
        }
        writes[id] = WriteSession(
            handle: try FileHandle(forWritingTo: temporary),
            target: url,
            temporary: temporary
        )
        return ["id": id]
    }

    func writeChunk(id: String, data encoded: String) throws -> [String: Any] {
        guard let session = writes[id], let data = Data(base64Encoded: encoded), data.count <= Self.chunkSize else {
            throw PageStorageError.invalidWrite
        }
        try session.handle.write(contentsOf: data)
        return ["ok": true]
    }

    func commitWrite(id: String) throws -> [String: Any] {
        guard let session = writes[id] else { throw PageStorageError.invalidWrite }
        try session.handle.synchronize()
        try session.handle.close()
        if files.fileExists(atPath: session.target.path) {
            _ = try files.replaceItemAt(session.target, withItemAt: session.temporary)
        } else {
            try files.moveItem(at: session.temporary, to: session.target)
        }
        writes.removeValue(forKey: id)
        return ["ok": true]
    }

    func abortWrite(id: String) throws -> [String: Any] {
        guard let session = writes.removeValue(forKey: id) else { return ["ok": true] }
        try? session.handle.close()
        if files.fileExists(atPath: session.temporary.path) {
            try files.removeItem(at: session.temporary)
        }
        return ["ok": true]
    }
}

enum PageStorageError: LocalizedError {
    case invalidPath
    case notDirectory
    case isDirectory
    case directoryNotEmpty
    case invalidWrite
    case writeFailed

    var errorDescription: String? {
        switch self {
        case .invalidPath: return "invalid page path"
        case .notDirectory: return "not a directory"
        case .isDirectory: return "is a directory"
        case .directoryNotEmpty: return "directory not empty"
        case .invalidWrite: return "invalid page write session or chunk"
        case .writeFailed: return "page storage write failed"
        }
    }
}
