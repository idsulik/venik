import Foundation

enum CLI {
    static func run(_ args: [String], completion: @escaping (Result<Data, Error>) -> Void) {
        DispatchQueue.global(qos: .utility).async {
            let result = Result<Data, Error> {
                let process = Process()
                process.executableURL = Bundle.main.bundleURL.appendingPathComponent("Contents/Helpers/venik")
                process.arguments = args
                var env = ProcessInfo.processInfo.environment
                env["PATH"] = (env["PATH"] ?? "/usr/bin:/bin") + ":/opt/homebrew/bin:/usr/local/bin"
                process.environment = env
                let pipe = Pipe()
                process.standardOutput = pipe
                if args.first != "menu-data" { process.standardError = pipe }
                try process.run()
                let data = pipe.fileHandleForReading.readDataToEndOfFile()
                process.waitUntilExit()
                guard process.terminationStatus == 0 else {
                    let message = data.isEmpty ? "Could not read disk data. Check the scan folder and Venik configuration." :
                        String(decoding: data.suffix(1000), as: UTF8.self)
                    throw NSError(domain: "Venik", code: Int(process.terminationStatus),
                                  userInfo: [NSLocalizedDescriptionKey: message])
                }
                return data
            }
            DispatchQueue.main.async { completion(result) }
        }
    }
}
