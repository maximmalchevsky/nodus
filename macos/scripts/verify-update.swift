import CryptoKit
import Foundation

let args = CommandLine.arguments
guard args.count == 4, let publicKey = Data(base64Encoded: args[1]),
      let signature = Data(base64Encoded: args[2]),
      let verifier = try? Curve25519.Signing.PublicKey(rawRepresentation: publicKey),
      let archive = try? Data(contentsOf: URL(fileURLWithPath: args[3]), options: .mappedIfSafe),
      verifier.isValidSignature(signature, for: archive) else {
    FileHandle.standardError.write(Data("DMG signature does not match SUPublicEDKey\n".utf8))
    exit(1)
}
