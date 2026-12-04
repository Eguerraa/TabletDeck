// tabletdeck-calendar reads events from the Calendar app's accounts (iCloud, Google, Exchange…)
// with EventKit and prints them as JSON for the TabletDeck agent.
//
//   tabletdeck-calendar [--days N]   events from the start of today, N days (default 2)
//
// Output: {"events":[...]} or {"error":"..."}; exit code 2 when access is denied.
import EventKit
import Foundation

func emit(_ obj: Any, code: Int32 = 0) -> Never {
    let data = try! JSONSerialization.data(withJSONObject: obj, options: [])
    FileHandle.standardOutput.write(data)
    FileHandle.standardOutput.write("\n".data(using: .utf8)!)
    exit(code)
}

var days = 2
var args = CommandLine.arguments.dropFirst().makeIterator()
while let a = args.next() {
    if a == "--days", let v = args.next(), let n = Int(v) { days = max(1, min(n, 14)) }
}

let store = EKEventStore()
let denied = "Calendar access is off. Turn on tabletdeck in System Settings → Privacy & Security → Calendars."

switch EKEventStore.authorizationStatus(for: .event) {
case .fullAccess, .authorized:
    break
case .notDetermined:
    let sem = DispatchSemaphore(value: 0)
    var ok = false
    store.requestFullAccessToEvents { granted, _ in ok = granted; sem.signal() }
    if sem.wait(timeout: .now() + 120) == .timedOut { emit(["error": "No answer to the Calendar permission prompt yet."], code: 2) }
    if !ok { emit(["error": denied], code: 2) }
default:
    emit(["error": denied], code: 2)
}

func hex(_ c: CGColor?) -> String {
    guard let c = c, let rgb = c.converted(to: CGColorSpace(name: CGColorSpace.sRGB)!, intent: .defaultIntent, options: nil),
          let p = rgb.components, p.count >= 3 else { return "" }
    return String(format: "#%02x%02x%02x", Int(p[0] * 255), Int(p[1] * 255), Int(p[2] * 255))
}

let cal = Calendar.current
let start = cal.startOfDay(for: Date())
let end = cal.date(byAdding: .day, value: days, to: start)!
let events = store.events(matching: store.predicateForEvents(withStart: start, end: end, calendars: nil))

var out: [[String: Any]] = []
for e in events {
    if e.status == .canceled { continue }
    if let me = e.attendees?.first(where: { $0.isCurrentUser }), me.participantStatus == .declined { continue }
    let s = e.startDate.timeIntervalSince1970, en = e.endDate.timeIntervalSince1970
    // Text that may hold a meeting link; the agent picks the link out.
    let notes = String((e.notes ?? "").prefix(6000))
    out.append([
        "id": "\(e.calendarItemExternalIdentifier ?? e.eventIdentifier ?? UUID().uuidString)@\(Int(s))",
        "title": e.title ?? "",
        "start": Int(s), "end": Int(en),
        "allDay": e.isAllDay,
        "calendar": e.calendar.title,
        "color": hex(e.calendar.cgColor),
        "location": e.location ?? "",
        "url": e.url?.absoluteString ?? "",
        "notes": notes,
    ])
}
emit(["events": out])
