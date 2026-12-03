import type { LentKeyStatus } from "./gateway-types";

// Wording for the server's lent key (Phase 5 step 5), shared by Capture,
// Welcome and Settings.

/** "1 January" from "2027-01-01". */
export function resetDay(st: LentKeyStatus): string {
  return new Date(`${st.resetsOn}T00:00:00Z`).toLocaleDateString("en-GB", { day: "numeric", month: "long", timeZone: "UTC" });
}

export function lentUsedUp(st: LentKeyStatus): boolean {
  return st.used >= st.monthlyPlans;
}

/** One line on where the coach stands this month. */
export function lentLine(st: LentKeyStatus): string {
  if (lentUsedUp(st)) {
    return `You have used all ${st.monthlyPlans} plans this month on the shared key. Add your own key to keep going, or wait until ${resetDay(st)}.`;
  }
  return `Using the shared ${st.providerLabel} key: ${st.used} of ${st.monthlyPlans} new plans this month. Changes to a plan are not counted.`;
}
