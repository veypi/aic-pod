//
//  MobileHostCapabilities.swift
//  aic-pod · mobile/ios
//
//  暴露给移动端 JS Host 的原生能力：device_info / battery / calendar_* / fs_*。
//  错误统一抛 MobileHostFault（稳定 code + 可读 message）。
//

import Foundation
import UIKit
import EventKit

@MainActor
final class MobileHostCapabilityHandler {
    var serverOrigin: String?
    var nearbyRelay: (([String: Any]) async throws -> [String: Any])?
    var nearbyAttached: (() -> [[String: Any]])?
    var uiTabsRunner: ((Int) async throws -> String)?
    var uiScriptRunner: ((Int, String, [String: String]) async throws -> String)?
    private let files: MobileHostFileStore
    private let store = EKEventStore()

    init(files: MobileHostFileStore? = nil) {
        self.files = files ?? MobileHostFileStore()
    }

    func handle(method: String, params: [String: Any]) async throws -> Any {
        switch method {
        case "ui_tabs", "ui_script":
            return try await MobileHostUI.handle(method: method, params: params, tabsRunner: uiTabsRunner, scriptRunner: uiScriptRunner)
        case "device_info":
            return deviceInfo()
        case "battery":
            return battery()
        case "server_time":
            return try await serverTime()
        case "nearby_relay":
            guard let nearbyRelay else { throw MobileHostFault.unsupported("nearby relay is not configured") }
            guard let envelope = params["envelope"] as? [String: Any] else {
                throw MobileHostFault.invalidArgument("nearby_relay requires an envelope")
            }
            return try await nearbyRelay(envelope)
        case "nearby_attached":
            return nearbyAttached?() ?? []
        case "calendar_calendars":
            return try await calendarCalendars()
        case "calendar_events":
            return try await calendarEvents(params)
        case "calendar_create":
            return try await calendarCreate(params)
        case "calendar_update":
            return try await calendarUpdate(params)
        case "calendar_delete":
            return try await calendarDelete(params)
        case "fs_stat":
            return try files.stat(path: try stringParam(params, "path"))
        case "fs_read":
            return try files.read(
                path: try stringParam(params, "path"),
                offset: intParam(params, "offset") ?? 0,
                length: optionalIntParam(params, "length")
            )
        case "fs_write":
            return try files.write(
                path: try stringParam(params, "path"),
                dataBase64: try stringParam(params, "dataBase64"),
                append: params["append"] as? Bool ?? false
            )
        case "fs_list":
            return try files.list(path: try stringParam(params, "path"))
        case "fs_mkdir":
            return try files.mkdir(path: try stringParam(params, "path"))
        case "fs_remove":
            return try files.remove(
                path: try stringParam(params, "path"),
                recursive: params["recursive"] as? Bool ?? false
            )
        case "fs_move":
            return try files.move(src: try stringParam(params, "src"), dst: try stringParam(params, "dst"))
        default:
            throw MobileHostFault.unsupported("unsupported mobile host method: \(method)")
        }
    }

    private func serverTime() async throws -> [String: Any] {
        guard let origin = serverOrigin, !origin.isEmpty, let url = URL(string: origin + "/api/time") else {
            throw MobileHostFault.unavailable("server origin not set for clock sync")
        }
        let config = URLSessionConfiguration.ephemeral
        config.httpCookieStorage = nil
        config.timeoutIntervalForRequest = 5
        let session = URLSession(configuration: config)
        defer { session.finishTasksAndInvalidate() }
        do {
            let (data, resp) = try await session.data(from: url)
            guard let http = resp as? HTTPURLResponse, http.statusCode == 200,
                  let obj = try? JSONSerialization.jsonObject(with: data) as? [String: Any],
                  let now = (obj["now"] as? NSNumber)?.int64Value, now > 0 else {
                throw MobileHostFault.unavailable("time endpoint returned invalid response")
            }
            return ["server_ms": now]
        } catch let fault as MobileHostFault {
            throw fault
        } catch {
            throw MobileHostFault.unavailable("time endpoint request failed")
        }
    }

    // MARK: - 设备与电池

    private func deviceInfo() -> [String: Any] {
        var uts = utsname()
        uname(&uts)
        let machine = withUnsafePointer(to: &uts.machine) { ptr in
            ptr.withMemoryRebound(to: CChar.self, capacity: 256) { String(cString: $0) }
        }
        // 模拟器上 uname.machine 是宿主 CPU 架构（arm64），真实机型标识在 SIMULATOR_MODEL_IDENTIFIER；
        // 真机 uname.machine 即硬件型号标识（如 iPhone17,1）。
        let model = resolveDeviceModelIdentifier(
            environment: ProcessInfo.processInfo.environment,
            machine: machine,
            fallbackModel: UIDevice.current.model
        )
        let info = Bundle.main.infoDictionary
        let appVersion = info?["CFBundleShortVersionString"] as? String ?? "0.1.0"
        return [
            "os": "ios",
            "os_version": UIDevice.current.systemVersion,
            "model": model,
            "name": UIDevice.current.name,
            "app_version": appVersion,
            "locale": Locale.current.identifier,
        ]
    }

    private func battery() -> [String: Any] {
        UIDevice.current.isBatteryMonitoringEnabled = true
        let device = UIDevice.current
        let level = device.batteryLevel < 0 ? -1.0 : Double(device.batteryLevel)
        let stateName: String
        switch device.batteryState {
        case .unplugged: stateName = "unplugged"
        case .charging: stateName = "charging"
        case .full: stateName = "full"
        default: stateName = "unknown"
        }
        return [
            "level": level,
            "charging": device.batteryState == .charging,
            "state": stateName,
        ]
    }

    // MARK: - 日程权限

    private func ensureCalendarAccess() async throws {
        let status = EKEventStore.authorizationStatus(for: .event)
        switch status {
        case .fullAccess:
            return
        case .notDetermined:
            guard UIApplication.shared.applicationState == .active else {
                throw MobileHostFault.permissionDenied("Calendar permission has not been granted yet; bring the app to foreground to authorize.")
            }
            do {
                let granted = try await store.requestFullAccessToEvents()
                guard granted else {
                    throw MobileHostFault.permissionDenied("Calendar full access was denied. Please allow calendar access in Settings.")
                }
            } catch let fault as MobileHostFault {
                throw fault
            } catch {
                throw MobileHostFault.permissionDenied("Calendar access request failed: \(error.localizedDescription)")
            }
        case .denied, .restricted:
            throw MobileHostFault.permissionDenied("Calendar access is denied or restricted. Please allow calendar access in system Settings.")
        case .writeOnly:
            throw MobileHostFault.permissionDenied("Only add-only calendar access is granted; full calendar access is required to read events.")
        default:
            throw MobileHostFault.permissionDenied("Calendar access is unavailable.")
        }
    }

    private func calendarCalendars() async throws -> [String: Any] {
        try await ensureCalendarAccess()
        let calendars = store.calendars(for: .event).map { cal -> [String: Any] in
            var item: [String: Any] = [
                "id": cal.calendarIdentifier,
                "title": cal.title,
                "read_only": cal.isImmutable || !cal.allowsContentModifications,
            ]
            if let color = hexColor(cal.cgColor) {
                item["color"] = color
            }
            if let source = cal.source?.title, !source.isEmpty {
                item["source"] = source
            }
            return item
        }
        return ["calendars": calendars]
    }

    private func hexColor(_ color: CGColor) -> String? {
        let ui = UIColor(cgColor: color)
        var r: CGFloat = 0, g: CGFloat = 0, b: CGFloat = 0, a: CGFloat = 0
        guard ui.getRed(&r, green: &g, blue: &b, alpha: &a) else { return nil }
        return String(format: "#%02X%02X%02X", Int(round(r * 255)), Int(round(g * 255)), Int(round(b * 255)))
    }

    private func calendarEvents(_ params: [String: Any]) async throws -> [String: Any] {
        try await ensureCalendarAccess()
        guard let startMs = int64Param(params, "startMs"), let endMs = int64Param(params, "endMs"),
              endMs >= startMs else {
            throw MobileHostFault.invalidArgument("startMs and endMs are required and endMs must be >= startMs")
        }
        let calendars: [EKCalendar]
        if let calendarId = params["calendarId"] as? String, !calendarId.isEmpty {
            guard let cal = store.calendar(withIdentifier: calendarId) else {
                throw MobileHostFault.notFound("calendar not found")
            }
            calendars = [cal]
        } else {
            calendars = store.calendars(for: .event)
        }
        let start = Date(timeIntervalSince1970: TimeInterval(startMs) / 1000.0)
        let end = Date(timeIntervalSince1970: TimeInterval(endMs) / 1000.0)
        let predicate = store.predicateForEvents(withStart: start, end: end, calendars: calendars)
        let rawLimit = intParam(params, "limit") ?? 100
        let limit = max(1, min(500, rawLimit))
        let events = store.events(matching: predicate)
            .sorted { lhs, rhs in
                if lhs.startDate == rhs.startDate {
                    return lhs.eventIdentifier < rhs.eventIdentifier
                }
                return lhs.startDate < rhs.startDate
            }
            .prefix(limit)
            .map { event -> [String: Any] in
                var item: [String: Any] = [
                    "id": event.eventIdentifier ?? "",
                    "calendarId": event.calendar?.calendarIdentifier ?? "",
                    "title": event.title ?? "",
                    "startMs": Int64((event.startDate.timeIntervalSince1970 * 1000).rounded()),
                    "endMs": Int64((event.endDate.timeIntervalSince1970 * 1000).rounded()),
                    "allDay": event.isAllDay,
                ]
                if let location = event.location, !location.isEmpty { item["location"] = location }
                if let notes = event.notes, !notes.isEmpty { item["notes"] = notes }
                return item
            }
        return ["events": Array(events)]
    }

    private func writableCalendars() -> [EKCalendar] {
        store.calendars(for: .event).filter { $0.allowsContentModifications }
    }

    private func pickCalendar(calendarId: String?, defaultForNew: Bool) throws -> EKCalendar {
        if let calendarId, !calendarId.isEmpty {
            guard let cal = store.calendar(withIdentifier: calendarId) ?? store.calendars(for: .event).first(where: { $0.calendarIdentifier == calendarId }) else {
                throw MobileHostFault.notFound("calendar not found")
            }
            guard cal.allowsContentModifications else {
                throw MobileHostFault.invalidArgument("calendar is read-only")
            }
            return cal
        }
        if defaultForNew, let def = store.defaultCalendarForNewEvents, def.allowsContentModifications {
            return def
        }
        if let first = writableCalendars().first { return first }
        throw MobileHostFault.invalidArgument("no writable calendar available")
    }

    private func calendarCreate(_ params: [String: Any]) async throws -> [String: Any] {
        try await ensureCalendarAccess()
        guard let title = params["title"] as? String else {
            throw MobileHostFault.invalidArgument("title is required")
        }
        guard let startMs = int64Param(params, "startMs"), let endMs = int64Param(params, "endMs"),
              endMs >= startMs else {
            throw MobileHostFault.invalidArgument("startMs and endMs are required and endMs must be >= startMs")
        }
        let calendar = try pickCalendar(calendarId: params["calendarId"] as? String, defaultForNew: true)
        let event = EKEvent(eventStore: store)
        event.calendar = calendar
        event.title = title
        event.startDate = Date(timeIntervalSince1970: TimeInterval(startMs) / 1000.0)
        event.endDate = Date(timeIntervalSince1970: TimeInterval(endMs) / 1000.0)
        event.isAllDay = params["allDay"] as? Bool ?? false
        if let location = params["location"] as? String { event.location = location }
        if let notes = params["notes"] as? String { event.notes = notes }
        do {
            try store.save(event, span: .thisEvent, commit: true)
        } catch {
            throw mapCalendarError(error, fallback: "failed to create calendar event")
        }
        return ["id": event.eventIdentifier ?? ""]
    }

    private func calendarUpdate(_ params: [String: Any]) async throws -> [String: Any] {
        try await ensureCalendarAccess()
        let id = try stringParam(params, "id")
        guard let event = findEvent(id: id) else {
            throw MobileHostFault.notFound("calendar event not found")
        }
        if let title = params["title"] as? String { event.title = title }
        let startMs = int64Param(params, "startMs")
        let endMs = int64Param(params, "endMs")
        if startMs != nil || endMs != nil {
            let currentStart = Int64((event.startDate.timeIntervalSince1970 * 1000).rounded())
            let currentEnd = Int64((event.endDate.timeIntervalSince1970 * 1000).rounded())
            let newStart = startMs ?? currentStart
            let newEnd = endMs ?? currentEnd
            guard newEnd >= newStart else {
                throw MobileHostFault.invalidArgument("endMs must be >= startMs")
            }
            event.startDate = Date(timeIntervalSince1970: TimeInterval(newStart) / 1000.0)
            event.endDate = Date(timeIntervalSince1970: TimeInterval(newEnd) / 1000.0)
        }
        if let allDay = params["allDay"] as? Bool { event.isAllDay = allDay }
        if params.keys.contains("location") {
            let value = params["location"] as? String ?? ""
            event.location = value.isEmpty ? nil : value
        }
        if params.keys.contains("notes") {
            let value = params["notes"] as? String ?? ""
            event.notes = value.isEmpty ? nil : value
        }
        if let calendarId = params["calendarId"] as? String, !calendarId.isEmpty {
            event.calendar = try pickCalendar(calendarId: calendarId, defaultForNew: false)
        }
        do {
            try store.save(event, span: .thisEvent, commit: true)
        } catch {
            throw mapCalendarError(error, fallback: "failed to update calendar event")
        }
        return ["ok": true]
    }

    private func calendarDelete(_ params: [String: Any]) async throws -> [String: Any] {
        try await ensureCalendarAccess()
        let id = try stringParam(params, "id")
        guard let event = findEvent(id: id) else {
            throw MobileHostFault.notFound("calendar event not found")
        }
        do {
            try store.remove(event, span: .thisEvent, commit: true)
        } catch {
            throw mapCalendarError(error, fallback: "failed to delete calendar event")
        }
        return ["ok": true]
    }

    private func findEvent(id: String) -> EKEvent? {
        guard let event = store.event(withIdentifier: id), event.eventIdentifier == id else { return nil }
        return event
    }

    private func mapCalendarError(_ error: Error, fallback: String) -> MobileHostFault {
        let ns = error as NSError
        if ns.domain == EKErrorDomain {
            // EKErrorEventNotFound = 4
            if ns.code == 4 { return .notFound("calendar event not found") }
            return .invalidArgument(ns.localizedDescription)
        }
        return .internalError(fallback)
    }

    // MARK: - 参数取值

    private func stringParam(_ params: [String: Any], _ key: String) throws -> String {
        guard let value = params[key] as? String else {
            throw MobileHostFault.invalidArgument("missing or invalid parameter: \(key)")
        }
        return value
    }

    private func optionalIntParam(_ params: [String: Any], _ key: String) -> Int? {
        guard let num = params[key] as? NSNumber else { return nil }
        return num.intValue
    }

    private func intParam(_ params: [String: Any], _ key: String) -> Int? {
        optionalIntParam(params, key)
    }

    private func int64Param(_ params: [String: Any], _ key: String) -> Int64? {
        guard let num = params[key] as? NSNumber else { return nil }
        return num.int64Value
    }
}
