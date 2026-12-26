import AppKit
import ServiceManagement
import UserNotifications

enum NotificationFailure: LocalizedError {
    case denied
    case other(Error)

    var errorDescription: String? {
        switch self {
        case .denied:
            return "In System Settings → Notifications → Venik, turn on Allow Notifications. Then send the test again."
        case .other(let error):
            return error.localizedDescription
        }
    }

    static func classify(_ error: Error) -> Self {
        let ns = error as NSError
        if ns.domain == UNErrorDomain && ns.code == UNError.Code.notificationsNotAllowed.rawValue {
            return .denied
        }
        return .other(error)
    }
}

func notify(title: String, body: String, completion: @escaping (NotificationFailure?) -> Void) {
    let center = UNUserNotificationCenter.current()
    func send() {
        let content = UNMutableNotificationContent()
        content.title = title
        content.body = body
        let request = UNNotificationRequest(identifier: UUID().uuidString, content: content, trigger: nil)
        center.add(request) { completion($0.map(NotificationFailure.classify)) }
    }
    center.getNotificationSettings { settings in
        switch settings.authorizationStatus {
        case .denied: completion(.denied)
        case .notDetermined:
            center.requestAuthorization(options: [.alert]) { allowed, error in
                if let error { completion(.classify(error)) }
                else if allowed { send() }
                else { completion(.denied) }
            }
        default: send()
        }
    }
}

final class MenuBar: NSObject, NSApplicationDelegate, NSMenuDelegate, UNUserNotificationCenterDelegate {
    private let item = NSStatusBar.system.statusItem(withLength: NSStatusItem.squareLength)
    private let dashboard = Dashboard()
    private let menu = NSMenu()
    private var summary: Summary?
    private var root = UserDefaults.standard.string(forKey: "scanRoot") ?? "/"
    private var busy: String?
    private var failure: String?
    private var generation = 0
    private var window: NSWindow?
    private var scanOutput = ""
    private let icon = broom(19, template: true)
    private let appIcon = Bundle.main.url(forResource: "Venik", withExtension: "icns")
        .flatMap { NSImage(contentsOf: $0) } ?? broom(128, template: false)

    func applicationDidFinishLaunching(_ notification: Notification) {
        NSApp.applicationIconImage = appIcon
        UNUserNotificationCenter.current().delegate = self
        menu.autoenablesItems = false
        menu.delegate = self
        item.menu = menu
        refresh()
    }

    private func render() {
        item.button?.image = busy == nil ? icon : NSImage(systemSymbolName: "hourglass", accessibilityDescription: busy)
        item.button?.toolTip = busy ?? "Venik"
        dashboard.display(summary, root: root, status: busy ?? failure)
        menu.removeAllItems()
        let header = NSMenuItem()
        header.view = dashboard
        menu.addItem(header)
        func add(_ title: String, _ symbol: String, _ action: Selector, enabled: Bool = true, to target: NSMenu? = nil) {
            let entry = (target ?? menu).addItem(withTitle: title, action: action, keyEquivalent: "")
            entry.target = self
            entry.image = NSImage(systemSymbolName: symbol, accessibilityDescription: nil)
            entry.isEnabled = enabled
        }
        menu.addItem(.separator())
        add(busy ?? "Scan Now", "viewfinder", #selector(scan), enabled: busy == nil)
        if !scanOutput.isEmpty { add("View Scan Results…", "doc.text", #selector(results)) }
        add("View Suggestions…", "lightbulb", #selector(suggestions), enabled: (summary?.ReportAt ?? 0) > 0)
        add("Refresh Suggestions", "arrow.clockwise", #selector(check), enabled: busy == nil)
        add("Open Disk Storage…", "internaldrive", #selector(storage))
        menu.addItem(.separator())
        let settings = NSMenu()
        settings.autoenablesItems = false
        let parent = menu.addItem(withTitle: "Settings", action: nil, keyEquivalent: "")
        parent.image = NSImage(systemSymbolName: "gearshape", accessibilityDescription: nil)
        parent.submenu = settings
        if #available(macOS 13, *) {
            add("Launch at Login", "power", #selector(login), to: settings)
            settings.items.last?.state = SMAppService.mainApp.status == .enabled ? .on : .off
        }
        add("Choose Scan Folder…", "folder", #selector(choose), enabled: busy == nil, to: settings)
        add("Use Startup Disk", "internaldrive", #selector(resetRoot), enabled: busy == nil && root != "/", to: settings)
        add("Open Downloads", "arrow.down.circle", #selector(downloads), to: settings)
        add("Notification Settings…", "bell.badge", #selector(notificationSettings), to: settings)
        add("Send Test Notification", "bell", #selector(test), to: settings)
        menu.addItem(.separator())
        add("Quit Venik", "power", #selector(quit), enabled: busy == nil)
        menu.items.last?.keyEquivalent = "q"
    }

    func menuWillOpen(_ menu: NSMenu) { refresh() }

    private func refresh() {
        generation += 1
        let request = generation
        render()
        CLI.run(["menu-data", root]) { [self] result in
            guard request == generation else { return }
            do {
                summary = try JSONDecoder().decode(Summary.self, from: result.get())
                failure = nil
            } catch {
                summary = nil
                failure = error.localizedDescription
            }
            render()
        }
    }

    private func start(_ args: [String], title: String) {
        guard busy == nil else { return }
        busy = title
        render()
        CLI.run(args) { [self] result in
            busy = nil
            refresh()
            switch result {
            case .success(let data):
                let text = String(decoding: data, as: UTF8.self)
                if args.first == "scan" {
                    scanOutput = text
                    results()
                } else {
                    show("Cleanup suggestions", text)
                }
            case .failure(let error): show("Venik error", error.localizedDescription)
            }
        }
    }

    @objc private func scan() {
        start(["scan", root, "--save", "--no-color", "--depth", "3", "--top", "10"], title: "Scanning…")
    }
    @objc private func check() { start(["suggest", "--no-color"], title: "Checking suggestions…") }
    @objc private func results() { show("Scan results — " + root, scanOutput) }
    @objc private func suggestions() { if let summary { show("Cleanup suggestions", summary.report) } }
    @objc private func quit() { NSApp.terminate(nil) }

    private func show(_ title: String, _ text: String) {
        let w = window ?? NSWindow(contentRect: NSRect(x: 0, y: 0, width: 820, height: 560),
            styleMask: [.titled, .closable, .resizable, .miniaturizable], backing: .buffered, defer: false)
        w.isReleasedWhenClosed = false
        w.title = title
        let scroll = NSTextView.scrollableTextView()
        let view = scroll.documentView as! NSTextView
        view.isEditable = false
        view.isAutomaticLinkDetectionEnabled = false
        view.font = .monospacedSystemFont(ofSize: 13, weight: .regular)
        view.textContainerInset = NSSize(width: 20, height: 18)
        view.string = text
        w.contentView = scroll
        if window == nil { w.center() }
        window = w
        NSApp.activate(ignoringOtherApps: true)
        w.makeKeyAndOrderFront(nil)
    }

    private func selectRoot(_ path: String) {
        root = path
        UserDefaults.standard.set(path, forKey: "scanRoot")
        summary = nil
        scanOutput = ""
        failure = nil
        refresh()
    }

    @objc private func resetRoot() { selectRoot("/") }
    @objc private func choose() {
        let panel = NSOpenPanel()
        panel.canChooseDirectories = true
        panel.canChooseFiles = false
        panel.prompt = "Choose"
        NSApp.activate(ignoringOtherApps: true)
        if panel.runModal() == .OK, let url = panel.url { selectRoot(url.path) }
    }

    @available(macOS 13, *)
    @objc private func login() {
        let service = SMAppService.mainApp
        do {
            if service.status == .enabled { try service.unregister() }
            else if service.status != .requiresApproval { try service.register() }
            if service.status == .requiresApproval { SMAppService.openSystemSettingsLoginItems() }
        } catch { show("Launch at Login", error.localizedDescription) }
    }

    @objc private func downloads() {
        NSWorkspace.shared.open(FileManager.default.homeDirectoryForCurrentUser.appendingPathComponent("Downloads"))
    }

    @objc private func storage() {
        NSWorkspace.shared.open(URL(string: "x-apple.systempreferences:com.apple.settings.Storage")!)
    }

    @objc private func notificationSettings() {
        let id = Bundle.main.bundleIdentifier ?? ""
        NSWorkspace.shared.open(URL(string: "x-apple.systempreferences:com.apple.Notifications-Settings.extension?id=\(id)")!)
    }

    @objc private func test() {
        notify(title: "Test notification", body: dashboard.space.stringValue) { error in
            guard let error else { return }
            DispatchQueue.main.async {
                let alert = NSAlert()
                alert.icon = self.appIcon
                alert.informativeText = error.localizedDescription
                NSApp.activate(ignoringOtherApps: true)
                switch error {
                case .denied:
                    alert.messageText = "Notifications are off for Venik"
                    alert.addButton(withTitle: "Open Settings…")
                    alert.addButton(withTitle: "Cancel")
                    if alert.runModal() == .alertFirstButtonReturn { self.notificationSettings() }
                case .other:
                    alert.messageText = "Could not send notification"
                    alert.runModal()
                }
            }
        }
    }

    func userNotificationCenter(_ center: UNUserNotificationCenter,
        willPresent notification: UNNotification,
        withCompletionHandler completion: @escaping (UNNotificationPresentationOptions) -> Void) {
        completion([.banner, .list])
    }
}

let app = NSApplication.shared
let args = CommandLine.arguments
if args.count == 4 && args[1] == "--agent" {
    guard #available(macOS 13, *), ["watch", "snapshot"].contains(args[3]) else { exit(2) }
    let service = SMAppService.agent(plistName: "io.github.idsulik.venik.\(args[3]).plist")
    do {
        switch args[2] {
        case "register":
            if service.status == .notRegistered || service.status == .notFound { try service.register() }
        case "unregister":
            if service.status != .notRegistered { try service.unregister() }
        case "status": break
        default: exit(2)
        }
        switch service.status {
        case .enabled: print("enabled")
        case .requiresApproval: print("requires approval")
        case .notRegistered: print("not registered")
        case .notFound: print("not found")
        @unknown default: print("unknown")
        }
        exit(0)
    } catch {
        fputs("\(error)\n", stderr)
        exit(1)
    }
}
if args.count == 4 && args[1] == "--notify" {
    // A CLI alert must work even when the menu bar is closed.
    notify(title: args[2], body: args[3]) { error in
        if let error {
            fputs(error.localizedDescription + "\n", stderr)
            exit(1)
        }
        exit(0)
    }
    dispatchMain()
}
let menuBar = MenuBar()
app.delegate = menuBar
app.run()
