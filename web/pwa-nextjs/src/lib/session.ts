// The session is an httpOnly cookie set by the gateway (Phase 5 step 3):
// JavaScript cannot read it, so this app never holds the token. Whether the
// coach is signed in is learned by asking the gateway (`getMe`); a 401 sends
// the coach to /login (src/lib/api.ts).

const LEGACY_TOKEN_KEY = "cb.token";

/** Removes the token that builds before Phase 5 step 3 kept in localStorage. */
export function dropLegacyToken(): void {
  try {
    window.localStorage.removeItem(LEGACY_TOKEN_KEY);
  } catch {
    // nothing stored, or no storage
  }
}
