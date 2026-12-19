import AppKit
import Darwin

if let code = CookieExport.runCLI(Array(CommandLine.arguments.dropFirst())) {
    exit(code)
}

let app = NSApplication.shared
app.setActivationPolicy(.accessory)
let controller = AppController()
app.delegate = controller
app.run()
