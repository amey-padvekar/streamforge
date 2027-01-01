// The app for the person who shares. It asks before sharing, runs the agent, and shows that sharing is on.

import AppKit
import ShareRequest

enum State {
    case idle(note: String?)
    case asking(ShareRequest, note: String?)
    case sharing(ShareRequest)
}

@MainActor
final class App: NSObject, NSApplicationDelegate {
    private let window = NSWindow(
        contentRect: NSRect(x: 0, y: 0, width: 440, height: 240), styleMask: [.titled, .closable, .miniaturizable], backing: .buffered, defer: false)
    private let address = NSTextField()
    private var agent: Process?
    private var lifeline: Pipe?  // The agent stops when this closes, even if this app crashes.
    private var state = State.idle(note: nil) {
        didSet { show() }
    }

    func applicationDidFinishLaunching(_: Notification) {
        window.title = "StreamForge"
        window.isReleasedWhenClosed = false
        address.stringValue = UserDefaults.standard.string(forKey: "server") ?? ""
        address.placeholderString = "stream.example.com"
        address.setAccessibilityLabel("Server address")
        address.target = self
        address.action = #selector(openSharePage)
        show()
        window.center()
        bringForward()
    }

    func application(_: NSApplication, open urls: [URL]) {
        guard let url = urls.last else { return }
        guard let request = ShareRequest(url: url) else {
            if agent == nil {
                state = .idle(note: "That link is damaged. Create a new one on the share page.")
            }
            bringForward()
            return
        }
        // A session that is being shared goes on until the user agrees to the new one.
        state = .asking(request, note: nil)
        bringForward()
    }

    func applicationShouldHandleReopen(_: NSApplication, hasVisibleWindows _: Bool) -> Bool {
        bringForward()
        return false
    }

    func applicationShouldTerminateAfterLastWindowClosed(_: NSApplication) -> Bool { agent == nil }

    func applicationWillTerminate(_: Notification) { stopAgent() }

    private func bringForward() {
        window.makeKeyAndOrderFront(nil)
        NSApp.activate(ignoringOtherApps: true)
    }

    // MARK: Actions

    @objc private func openSharePage() {
        guard let server = serverAddress(address.stringValue) else {
            state = .idle(note: "Enter the address of your StreamForge server, such as stream.example.com.")
            return
        }
        UserDefaults.standard.set(address.stringValue, forKey: "server")
        NSWorkspace.shared.open(server)
    }

    @objc private func cancel() {
        if case .asking = state, let current = sharedRequest {
            state = .sharing(current)
        } else {
            state = .idle(note: nil)
        }
    }

    @objc private func start() {
        guard case .asking(let request, let note) = state else { return }
        guard CGPreflightScreenCaptureAccess() || CGRequestScreenCaptureAccess() else {
            state = .asking(request, note: "Allow StreamForge in System Settings, under Privacy & Security, Screen & System Audio Recording. Then quit this app and choose Open StreamForge on the page again.")
            return
        }
        // The second time, go on without control if the user does not want to allow it.
        if request.allowsControl, note == nil, !CGPreflightPostEventAccess(), !CGRequestPostEventAccess() {
            state = .asking(request, note: "To let others use your mouse and keyboard, allow StreamForge in System Settings, under Privacy & Security, Accessibility. Then choose Start sharing again. Without it, they can only watch.")
            return
        }
        stopAgent()
        do {
            try startAgent(request)
            state = .sharing(request)
        } catch {
            state = .idle(note: "Sharing could not start: \(error.localizedDescription)")
        }
    }

    @objc private func stop() {
        stopAgent()
        state = .idle(note: "Sharing stopped. To cancel the links too, choose End session on the share page.")
    }

    // MARK: Agent

    private var sharedRequest: ShareRequest?

    private static let log = FileManager.default.urls(for: .libraryDirectory, in: .userDomainMask)[0].appending(path: "Logs/StreamForge.log")

    private func startAgent(_ request: ShareRequest) throws {
        FileManager.default.createFile(atPath: Self.log.path, contents: nil, attributes: [.posixPermissions: 0o600])
        let process = Process(), pipe = Pipe()
        process.executableURL = Bundle.main.url(forAuxiliaryExecutable: "streamforge-agent")
        process.environment = request.environment.merging(["EXIT_WITH_PARENT": "true", "NO_COLOR": "1"]) { value, _ in value }
        process.standardInput = pipe
        process.standardOutput = FileHandle.nullDevice
        process.standardError = try FileHandle(forWritingTo: Self.log)
        process.terminationHandler = { process in
            let ended = process.terminationStatus == 0 && process.terminationReason == .exit
            DispatchQueue.main.async { MainActor.assumeIsolated { self.agentStopped(process, sessionEnded: ended) } }
        }
        try process.run()
        (agent, lifeline, sharedRequest) = (process, pipe, request)
    }

    private func stopAgent() {
        agent?.terminate()
        (agent, lifeline, sharedRequest) = (nil, nil, nil)
    }

    private func agentStopped(_ process: Process, sessionEnded: Bool) {
        guard process === agent else { return }  // The user stopped it.
        (agent, lifeline, sharedRequest) = (nil, nil, nil)
        if case .asking = state { return }
        state = .idle(note: sessionEnded ? "The session has ended. Nobody can see your screen." : "Sharing stopped because of a problem. Details are in ~/Library/Logs/StreamForge.log.")
        bringForward()
    }

    // MARK: Window

    private func show() {
        var views: [NSView] = []
        switch state {
        case .idle(let note):
            let open = button("Open share page", #selector(openSharePage), isDefault: true)
            address.widthAnchor.constraint(equalToConstant: 250).isActive = true
            views = [heading("Share your screen"), text(note ?? "Create a link on your StreamForge page, then choose Open StreamForge there."), row([address, open])]
        case .asking(let request, let note):
            let question = request.allowsControl ? "Share and allow control?" : "Share your screen?"
            var details = "\(request.site) asks to share your whole screen with everyone who has the link."
            if request.allowsControl {
                details += " People with the control link can use your mouse and keyboard."
            }
            details += " Only continue if you created this link yourself, or trust who sent you here."
            views = [heading(question), text(details)]
            if !request.isEncrypted {
                views.append(text("The connection to this server is not encrypted. Others on the network could take over the session.", isWarning: true))
            }
            if let note {
                views.append(text(note, isWarning: true))
            }
            // Return must not start sharing by accident, so neither button is the default.
            views.append(row([button("Start sharing", #selector(start)), button("Cancel", #selector(cancel), isCancel: true)]))
        case .sharing(let request):
            let who = request.allowsControl ? "see it, and use your mouse and keyboard if they have the control link" : "see it"
            views = [heading("Sharing is on"), text("Everyone with the link from \(request.site) can \(who). You can close this window; sharing goes on until you stop it or quit."), button("Stop sharing", #selector(stop))]
        }
        let stack = NSStackView(views: views)
        stack.orientation = .vertical
        stack.alignment = .leading
        stack.spacing = 14
        stack.edgeInsets = NSEdgeInsets(top: 24, left: 28, bottom: 28, right: 28)
        stack.widthAnchor.constraint(equalToConstant: 440).isActive = true
        window.contentView = stack
        window.setContentSize(stack.fittingSize)
        NSApp.dockTile.badgeLabel = agent == nil ? nil : "On"
    }

    private func heading(_ string: String) -> NSTextField {
        let label = NSTextField(labelWithString: string)
        label.font = .systemFont(ofSize: 22, weight: .bold)
        return label
    }

    private func text(_ string: String, isWarning: Bool = false) -> NSTextField {
        let label = NSTextField(wrappingLabelWithString: string)
        label.preferredMaxLayoutWidth = 384
        label.font = .systemFont(ofSize: 13, weight: isWarning ? .semibold : .regular)
        return label
    }

    private func row(_ views: [NSView]) -> NSStackView {
        let row = NSStackView(views: views)
        row.spacing = 10
        return row
    }

    private func button(_ title: String, _ action: Selector, isDefault: Bool = false, isCancel: Bool = false) -> NSButton {
        let button = NSButton(title: title, target: self, action: action)
        button.controlSize = .large
        button.keyEquivalent = isDefault ? "\r" : isCancel ? "\u{1b}" : ""
        return button
    }
}

/// Without a menu, Cmd+Q and pasting into the address would not work.
@MainActor
func mainMenu() -> NSMenu {
    let menu = NSMenu(), app = NSMenu(), edit = NSMenu(title: "Edit")
    app.addItem(withTitle: "Hide StreamForge", action: #selector(NSApplication.hide), keyEquivalent: "h")
    app.addItem(withTitle: "Quit StreamForge", action: #selector(NSApplication.terminate), keyEquivalent: "q")
    edit.addItem(withTitle: "Cut", action: #selector(NSText.cut), keyEquivalent: "x")
    edit.addItem(withTitle: "Copy", action: #selector(NSText.copy(_:)), keyEquivalent: "c")
    edit.addItem(withTitle: "Paste", action: #selector(NSText.paste), keyEquivalent: "v")
    edit.addItem(withTitle: "Select All", action: #selector(NSText.selectAll), keyEquivalent: "a")
    for submenu in [app, edit] {
        menu.addItem(NSMenuItem()).submenu = submenu
    }
    return menu
}

extension NSMenu {
    fileprivate func addItem(_ item: NSMenuItem) -> NSMenuItem {
        insertItem(item, at: numberOfItems)
        return item
    }
}

MainActor.assumeIsolated {
    let app = App()
    NSApplication.shared.delegate = app
    NSApp.setActivationPolicy(.regular)
    NSApp.mainMenu = mainMenu()
    withExtendedLifetime(app) { NSApp.run() }
}
