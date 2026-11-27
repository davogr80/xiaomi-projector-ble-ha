import AppKit
import Foundation

let app = NSApplication.shared
app.setActivationPolicy(.accessory)
app.activate(ignoringOtherApps: true)
let alert = NSAlert()
let ready = CommandLine.arguments.contains("--ready")
alert.messageText = "Emparejar la Pi con el proyector Xiaomi"
alert.informativeText = ready ? "Mira la proyección y pulsa Empezar cuando estés listo. Escribe el código del intento nuevo solo en el siguiente diálogo del Mac, no en el chat." : "Teclea los seis dígitos del intento actual que aparecen en la proyección. No se guardarán."
alert.addButton(withTitle: ready ? "Empezar" : "Emparejar")
alert.addButton(withTitle: "Cancelar")
let field = NSSecureTextField(frame: NSRect(x: 0, y: 0, width: 240, height: 24))
if !ready { alert.accessoryView = field; alert.window.initialFirstResponder = field }
alert.window.level = .modalPanel
let timer = Timer(timeInterval: ready ? 75 : 23, repeats: false) { _ in app.abortModal() }
RunLoop.current.add(timer, forMode: .modalPanel)
let result = alert.runModal()
timer.invalidate()
alert.window.orderOut(nil)
guard result == .alertFirstButtonReturn else { exit(2) }
if ready { exit(0) }
let bytes = field.stringValue.utf8
 guard bytes.count == 6 && bytes.allSatisfy({ $0 >= 48 && $0 <= 57 }) else { exit(3) }
FileHandle.standardOutput.write(Data(bytes))
