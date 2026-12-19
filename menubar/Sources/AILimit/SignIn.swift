import Foundation

/// Decides when a reading needs the user to sign in (or restore session access) again.
enum SignIn {
    private static let codes: Set<String> = [
        "not_logged_in", "session_expired", "auth_unavailable", "auth_expired", "keychain_locked",
        "browser_key_unavailable", "account_session_invalid", "token_expired", "platform_auth_expired",
        "google_platform_auth_unavailable", "gemini_session_expired", "gemini_session_missing",
        "grok_session_expired", "cloudflare_session_expired", "no_session",
    ]
    // The backend leaves some sign-in failures as `unknown_error`, e.g. Copilot's "sign-in not found".
    private static let phrases = [
        "sign-in", "sign in", "log in", "login", "logged in", "unauthorized", "session expired",
        "no cookies", "no google cookies", "cookies not found", "登录",
    ]

    static func required(_ reading: Record) -> Bool {
        if reading.flag("needs_human") { return true }
        // A first Google Flow auth failure is often transient; the backend waits for a second one.
        if let streak = reading.number("auth_failure_streak"), streak < 2 { return false }
        let found = ["error_class", "error_code", "refresh_error_code"].compactMap { reading.text($0) }
        if found.contains(where: codes.contains) { return true }
        if found.contains(where: { ["timeout", "upstream_error", "waiting_reset"].contains($0) }) { return false }
        let status = reading.text("status")
        guard reading["available"]?.boolean == false || status == "error" || status == "unavailable" else { return false }
        let message = (reading.text("error") ?? reading.text("unavailable_reason") ?? "").lowercased()
        return phrases.contains(where: message.contains)
    }

    /// The backend reports blocked local access (Keychain, disk, cookies) separately from a signed-out account.
    static func isAccessProblem(_ reading: Record) -> Bool {
        ["error_class", "error_code"].compactMap { reading.text($0) }
            .contains { ["permission_denied", "keychain_locked", "browser_key_unavailable"].contains($0) }
    }
}
