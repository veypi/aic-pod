//
//  MobileHostFileStore.swift
//  aic-pod · mobile/ios
//
//  移动端 JS Host 受管文件原语（Documents/aic-mobile-fs）。
//  只暴露逻辑路径（根 `/`），绝不把原生路径返回给 JS。
//  纯 Foundation 实现，便于用 macOS swiftc 直接跑单测。
//

import Foundation

final class MobileHostFileStore {
    static let maxChunk = 256 * 1024

    private let root: URL
    private let files: FileManager

    init(root: URL? = nil, files: FileManager = .default) {
        self.files = files
        self.root = (root ?? files.urls(for: .documentDirectory, in: .userDomainMask)[0]
            .appendingPathComponent("aic-mobile-fs", isDirectory: true)).standardizedFileURL
    }

    /// 启动或首次访问时确保根目录存在。
    func prepare() throws {
        _ = try resolvedRoot()
    }

    private func resolvedRoot() throws -> URL {
        do {
            try files.createDirectory(at: root, withIntermediateDirectories: true)
        } catch {
            throw mapError(error, fallbackCode: "unavailable", fallbackMessage: "file root unavailable")
        }
        let realRoot = root.resolvingSymlinksInPath().standardizedFileURL
        guard MobileHostPaths.isInside(realRoot.path, root: realRoot.path) else {
            throw MobileHostFault.internalError("invalid file root")
        }
        return realRoot
    }

    /// 将逻辑路径映射为 URL，并做 standardized + resolvingSymlinksInPath 双重根内校验。
    /// - Parameter mustExist: 目标必须已存在（解析最终真实路径）；false 时校验最近的已存在祖先。
    private func resolve(_ logical: String, mustExist: Bool) throws -> (url: URL, realRoot: URL, parts: [String]) {
        let parts = try MobileHostPaths.segments(for: logical)
        let realRoot = try resolvedRoot()
        var url = realRoot
        for part in parts {
            url.appendPathComponent(part, isDirectory: false)
        }
        url = url.standardizedFileURL
        guard MobileHostPaths.isInside(url.path, root: realRoot.path) else {
            throw MobileHostFault.permissionDenied("path escapes managed root")
        }

        var probe = url
        while !files.fileExists(atPath: probe.path) && probe.path != realRoot.path {
            let parent = probe.deletingLastPathComponent().standardizedFileURL
            if parent.path == probe.path { break }
            probe = parent
        }
        let resolvedProbe = probe.resolvingSymlinksInPath().standardizedFileURL
        guard MobileHostPaths.isInside(resolvedProbe.path, root: realRoot.path) else {
            throw MobileHostFault.permissionDenied("symlink escapes managed root")
        }
        if mustExist {
            let real = url.resolvingSymlinksInPath().standardizedFileURL
            guard MobileHostPaths.isInside(real.path, root: realRoot.path) else {
                throw MobileHostFault.permissionDenied("symlink escapes managed root")
            }
            return (real, realRoot, parts)
        }
        return (url, realRoot, parts)
    }

    private func existsLstat(_ url: URL) -> Bool {
        var st = Darwin.stat()
        return Darwin.lstat(url.path, &st) == 0
    }

    private func mtimeMs(_ attrs: [FileAttributeKey: Any]) -> Int {
        let date = attrs[.modificationDate] as? Date ?? Date(timeIntervalSince1970: 0)
        return Int((date.timeIntervalSince1970 * 1000).rounded())
    }

    // MARK: - 原语

    func stat(path: String) throws -> [String: Any] {
        let (url, _, _) = try resolve(path, mustExist: false)
        guard existsLstat(url) else { return ["kind": "none"] }
        let real = url.resolvingSymlinksInPath().standardizedFileURL
        let rootPath = realRootPath()
        guard MobileHostPaths.isInside(real.path, root: rootPath) else {
            throw MobileHostFault.permissionDenied("symlink escapes managed root")
        }
        guard files.fileExists(atPath: real.path) else {
            // 悬空软链：本身存在但指向已不存在
            return ["kind": "file", "size": 0, "mtimeMs": mtimeMs((try? files.attributesOfItem(atPath: url.path)) ?? [:])]
        }
        let attrs = try mapCocoa { try files.attributesOfItem(atPath: real.path) }
        if attrs[.type] as? FileAttributeType == .typeDirectory {
            return ["kind": "directory", "size": 0, "mtimeMs": mtimeMs(attrs)]
        }
        return [
            "kind": "file",
            "size": (attrs[.size] as? NSNumber)?.intValue ?? 0,
            "mtimeMs": mtimeMs(attrs),
        ]
    }

    private func realRootPath() -> String {
        root.resolvingSymlinksInPath().standardizedFileURL.path
    }

    func read(path: String, offset: Int = 0, length: Int? = nil) throws -> [String: Any] {
        guard offset >= 0 else { throw MobileHostFault.invalidArgument("offset must be >= 0") }
        let requested = length ?? Self.maxChunk
        guard requested >= 0 else { throw MobileHostFault.invalidArgument("length must be >= 0") }
        let count = min(requested, Self.maxChunk)
        let (url, _, _) = try resolve(path, mustExist: true)
        var isDir: ObjCBool = false
        guard files.fileExists(atPath: url.path, isDirectory: &isDir) else {
            throw MobileHostFault.notFound("file not found")
        }
        if isDir.boolValue { throw MobileHostFault.invalidArgument("cannot read a directory") }
        let attrs = try mapCocoa { try files.attributesOfItem(atPath: url.path) }
        let size = (attrs[.size] as? NSNumber)?.intValue ?? 0
        guard let handle = try? FileHandle(forReadingFrom: url) else {
            throw MobileHostFault.permissionDenied("cannot open file for reading")
        }
        defer { try? handle.close() }
        if offset >= size || count == 0 {
            return ["dataBase64": "", "size": size, "mtimeMs": mtimeMs(attrs)]
        }
        do {
            try handle.seek(toOffset: UInt64(offset))
            let data = try handle.read(upToCount: min(count, size - offset)) ?? Data()
            return ["dataBase64": data.base64EncodedString(), "size": size, "mtimeMs": mtimeMs(attrs)]
        } catch {
            throw mapError(error, fallbackCode: "internal", fallbackMessage: "read failed")
        }
    }

    func write(path: String, dataBase64: String, append: Bool = false) throws -> [String: Any] {
        guard let data = Data(base64Encoded: dataBase64) else {
            throw MobileHostFault.invalidArgument("dataBase64 is not valid base64")
        }
        let (url, _, parts) = try resolve(path, mustExist: false)
        guard !parts.isEmpty else { throw MobileHostFault.invalidArgument("cannot write to root") }
        let parent = url.deletingLastPathComponent()
        do {
            try files.createDirectory(at: parent, withIntermediateDirectories: true)
        } catch {
            throw mapError(error, fallbackCode: "internal", fallbackMessage: "create parent directory failed")
        }
        // 父目录创建后再次校验真实父目录仍在根内
        let realParent = parent.resolvingSymlinksInPath().standardizedFileURL
        guard MobileHostPaths.isInside(realParent.path, root: realRootPath()) else {
            throw MobileHostFault.permissionDenied("symlink escapes managed root")
        }
        if existsLstat(url) {
            var isDir: ObjCBool = false
            _ = files.fileExists(atPath: url.path, isDirectory: &isDir)
            if isDir.boolValue { throw MobileHostFault.invalidArgument("cannot write to a directory") }
        }
        do {
            if append {
                if !existsLstat(url) {
                    guard files.createFile(atPath: url.path, contents: Data()) else {
                        throw MobileHostFault.internalError("create file failed")
                    }
                }
                let handle = try FileHandle(forWritingTo: url)
                defer { try? handle.close() }
                try handle.seekToEnd()
                try handle.write(contentsOf: data)
            } else {
                try data.write(to: url, options: .atomic)
            }
        } catch let fault as MobileHostFault {
            throw fault
        } catch {
            throw mapError(error, fallbackCode: "internal", fallbackMessage: "write failed")
        }
        let attrs = (try? files.attributesOfItem(atPath: url.path)) ?? [:]
        let size = (attrs[.size] as? NSNumber)?.intValue ?? data.count
        return ["size": size, "mtimeMs": mtimeMs(attrs)]
    }

    func list(path: String) throws -> [String: Any] {
        let (url, _, _) = try resolve(path, mustExist: true)
        var isDir: ObjCBool = false
        guard files.fileExists(atPath: url.path, isDirectory: &isDir) else {
            throw MobileHostFault.notFound("directory not found")
        }
        guard isDir.boolValue else { throw MobileHostFault.invalidArgument("path is a file, not a directory") }
        let children = try mapCocoa {
            try files.contentsOfDirectory(at: url, includingPropertiesForKeys: nil, options: [])
        }
        var entries: [[String: Any]] = []
        for child in children {
            let childAttrs = (try? files.attributesOfItem(atPath: child.path)) ?? [:]
            let kind: String
            if (try? files.destinationOfSymbolicLink(atPath: child.path)) != nil {
                kind = "symlink"
            } else if childAttrs[.type] as? FileAttributeType == .typeDirectory {
                kind = "directory"
            } else {
                kind = "file"
            }
            var item: [String: Any] = ["name": child.lastPathComponent, "kind": kind]
            if kind != "directory" {
                item["size"] = (childAttrs[.size] as? NSNumber)?.intValue ?? 0
            }
            item["mtimeMs"] = mtimeMs(childAttrs)
            entries.append(item)
        }
        entries.sort { ($0["name"] as? String ?? "") < ($1["name"] as? String ?? "") }
        return ["entries": entries]
    }

    func mkdir(path: String) throws -> [String: Any] {
        let (url, _, _) = try resolve(path, mustExist: false)
        if existsLstat(url) {
            var isDir: ObjCBool = false
            _ = files.fileExists(atPath: url.path, isDirectory: &isDir)
            guard isDir.boolValue else { throw MobileHostFault.invalidArgument("a file exists at path") }
            return ["ok": true]
        }
        do {
            try files.createDirectory(at: url, withIntermediateDirectories: true)
        } catch {
            throw mapError(error, fallbackCode: "internal", fallbackMessage: "mkdir failed")
        }
        return ["ok": true]
    }

    func remove(path: String, recursive: Bool = false) throws -> [String: Any] {
        let (url, _, parts) = try resolve(path, mustExist: false)
        guard !parts.isEmpty else { throw MobileHostFault.invalidArgument("cannot remove managed root") }
        guard existsLstat(url) else { throw MobileHostFault.notFound("path not found") }
        var isDir: ObjCBool = false
        let isLink = (try? files.destinationOfSymbolicLink(atPath: url.path)) != nil
        _ = files.fileExists(atPath: url.path, isDirectory: &isDir)
        if isDir.boolValue && !isLink && !recursive {
            let children = (try? files.contentsOfDirectory(atPath: url.path)) ?? []
            guard children.isEmpty else {
                throw MobileHostFault.invalidArgument("directory is not empty; pass recursive: true")
            }
        }
        do {
            try files.removeItem(at: url)
        } catch {
            throw mapError(error, fallbackCode: "internal", fallbackMessage: "remove failed")
        }
        return ["ok": true]
    }

    func move(src: String, dst: String) throws -> [String: Any] {
        let (srcURL, _, srcParts) = try resolve(src, mustExist: false)
        let (dstURL, _, dstParts) = try resolve(dst, mustExist: false)
        guard !srcParts.isEmpty, !dstParts.isEmpty else {
            throw MobileHostFault.invalidArgument("cannot move managed root")
        }
        guard existsLstat(srcURL) else { throw MobileHostFault.notFound("source not found") }
        let realSrcParent = srcURL.deletingLastPathComponent().resolvingSymlinksInPath().standardizedFileURL
        let realDstParent = dstURL.deletingLastPathComponent().resolvingSymlinksInPath().standardizedFileURL
        guard MobileHostPaths.isInside(realSrcParent.path, root: realRootPath()),
              MobileHostPaths.isInside(realDstParent.path, root: realRootPath()) else {
            throw MobileHostFault.permissionDenied("symlink escapes managed root")
        }
        var dstIsDir: ObjCBool = false
        guard !files.fileExists(atPath: dstURL.path, isDirectory: &dstIsDir) && !existsLstat(dstURL) else {
            throw MobileHostFault.invalidArgument("destination already exists")
        }
        var srcIsDir: ObjCBool = false
        _ = files.fileExists(atPath: srcURL.path, isDirectory: &srcIsDir)
        if srcIsDir.boolValue {
            let srcPrefix = srcURL.resolvingSymlinksInPath().path + "/"
            guard !dstURL.resolvingSymlinksInPath().path.hasPrefix(srcPrefix) else {
                throw MobileHostFault.invalidArgument("cannot move a directory into itself")
            }
        }
        do {
            try files.moveItem(at: srcURL, to: dstURL)
        } catch {
            throw mapError(error, fallbackCode: "internal", fallbackMessage: "move failed")
        }
        return ["ok": true]
    }

    // MARK: - 错误映射（不外泄原生路径）

    private func mapCocoa<T>(_ work: () throws -> T) throws -> T {
        do { return try work() } catch {
            throw mapError(error, fallbackCode: "internal", fallbackMessage: "file operation failed")
        }
    }

    private func mapError(_ error: Error, fallbackCode: String, fallbackMessage: String) -> MobileHostFault {
        if let fault = error as? MobileHostFault { return fault }
        let ns = error as NSError
        if ns.domain == NSCocoaErrorDomain {
            switch ns.code {
            case NSFileNoSuchFileError, NSFileReadNoSuchFileError:
                return MobileHostFault.notFound("file or directory not found")
            case NSFileWriteNoPermissionError, NSFileReadNoPermissionError:
                return MobileHostFault.permissionDenied("permission denied")
            case NSFileWriteInvalidFileNameError:
                return MobileHostFault.invalidArgument("invalid file name")
            default:
                break
            }
        }
        switch fallbackCode {
        case "not_found": return .notFound(fallbackMessage)
        case "permission_denied": return .permissionDenied(fallbackMessage)
        case "invalid_argument": return .invalidArgument(fallbackMessage)
        case "unavailable": return .unavailable(fallbackMessage)
        default: return .internalError(fallbackMessage)
        }
    }
}
