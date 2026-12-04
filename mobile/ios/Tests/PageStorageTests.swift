import Foundation

@main
enum PageStorageTests {
    private static var count = 0

    private static func expect(_ condition: Bool, _ message: String) {
        count += 1
        precondition(condition, message)
    }

    private static func write(_ storage: PageStorage, _ path: String, _ data: Data) throws {
        let id = try storage.beginWrite(path: path)["id"] as! String
        var offset = 0
        while offset < data.count {
            let end = min(offset + PageStorage.chunkSize, data.count)
            _ = try storage.writeChunk(id: id, data: data.subdata(in: offset..<end).base64EncodedString())
            offset = end
        }
        _ = try storage.commitWrite(id: id)
    }

    private static func read(_ storage: PageStorage, _ path: String) throws -> Data {
        let info = try storage.stat(path: path)
        let size = info["size"] as! Int
        var output = Data()
        while output.count < size {
            let result = try storage.readChunk(
                path: path,
                offset: output.count,
                length: min(PageStorage.chunkSize, size - output.count)
            )
            output.append(Data(base64Encoded: result["data"] as! String)!)
        }
        return output
    }

    private static func run() throws {
        let parent = FileManager.default.temporaryDirectory
            .appendingPathComponent("ivec-page-storage-tests-\(UUID().uuidString)", isDirectory: true)
        defer { try? FileManager.default.removeItem(at: parent) }
        let root = parent.appendingPathComponent("page_storage", isDirectory: true)
        let storage = PageStorage(root: root)

        var bytes = Data(count: 300 * 1024 + 19)
        for index in bytes.indices { bytes[index] = UInt8(index % 251) }
        try write(storage, "/attachments/a/data.bin", bytes)
        expect(try read(storage, "/attachments/a/data.bin") == bytes, "chunked binary should round-trip")
        expect(try storage.stat(path: "/attachments")["kind"] as? String == "directory", "parents should be directories")
        let listing = try storage.list(path: "/attachments/a")["items"] as! [[String: Any]]
        expect(listing.count == 1 && listing[0]["name"] as? String == "data.bin", "list should return file metadata")

        try write(storage, "/note.txt", Data("before".utf8))
        let id = try storage.beginWrite(path: "/note.txt")["id"] as! String
        _ = try storage.writeChunk(id: id, data: Data("broken".utf8).base64EncodedString())
        _ = try storage.abortWrite(id: id)
        expect(try read(storage, "/note.txt") == Data("before".utf8), "abort should preserve old content")
        try write(storage, "/note.txt", Data())
        expect(try storage.stat(path: "/note.txt")["size"] as? Int == 0, "empty commit should truncate")

        do {
            _ = try storage.mkdir(path: "/../outside")
            preconditionFailure("path traversal must fail")
        } catch PageStorageError.invalidPath {
            count += 1
        }
        _ = try storage.mkdir(path: "/tmp/absolute")
        expect(FileManager.default.fileExists(
            atPath: root.appendingPathComponent("tmp/absolute", isDirectory: true).path
        ), "absolute-looking page paths must remain under page_storage")

        _ = try storage.createFile(path: "/empty.txt")
        _ = try storage.remove(path: "/empty.txt")
        expect(try storage.stat(path: "/empty.txt")["kind"] as? String == "none", "remove should delete files")
        print("PageStorageTests: \(count) passed")
    }

    static func main() {
        do { try run() } catch { fatalError("PageStorageTests failed: \(error)") }
    }
}
