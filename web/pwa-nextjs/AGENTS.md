# CoachBuddy Next.js PWA — Agent Rules (`web/pwa-nextjs`)

This directory contains `pwa-nextjs` (`:3000`), the TypeScript + Next.js 16 (App Router), React 19 + Tailwind CSS Progressive Web App for CrossFit and functional fitness coaches.

---

## 1. Directory Layout

- Routes (`src/app/`), each a client page:
  - `/` Capture: screenshot, comment, class length, Build plan.
  - `/plans/[id]` the plan in class order; progress while sections are built (SSE, `src/lib/usePlan.ts`). Change, Retry and Add an injury open `ChangeSheet`.
  - `/plans/[id]/versions` what each revision changed, with restore; `/plans/[id]/versions/[n]` an earlier version, read only.
  - `/history` plans by date, with search.
  - `/settings` profile, AI key, model (per-agent models under Advanced), sign out; `/settings/runs` the agent runs (what ran for each revision). Keys, models and runs appear only in Settings.
  - `/s/[code]` public share page; shows only what the gateway's share view returns.
  - `/login`, `/welcome` sign in or create an account with an invite code (`/login?invite=<code>` opens "Create account" with it filled in; codes come from `gateway invite create`); add the first AI key.
- `src/components/`: `PlanView.tsx` (timeline, warm-up, parts, athletes today, failed sections), `ChangeSheet.tsx` (the fixed chips add text to the instruction; only the instruction is sent), `ShareSheet.tsx`, `KeyForm.tsx`, `ModelSettings.tsx` (model for all agents and per agent; only providers with a key), `ui.tsx` (headers, icons, class length, error note).
- `src/lib/api.ts`: the gateway client. It throws `ApiError` with the gateway's reason; it never builds anything locally.
- `src/lib/plan.ts`: read-only helpers over the contract `Plan` (labels, tier order, today and injury rows).
- `src/lib/contract/`: TypeScript types generated from `schema/` by `scripts/gen-schema` (do not edit). Plan payloads use only these.
- `src/lib/gateway-types.ts`: shapes of gateway-only responses (auth, keys, models, share links), which are not in the plan contract.
- `src/app/globals.css` and `tailwind.config.ts`: the programme sheet look. Colours are CSS variables (`--paper`, `--ink`, `--sub`, `--rule`, `--accent`, `--card`); the defaults in `globals.css` match `DEFAULT_BRANDING`, and the layout overrides them from the branding file. Use the Tailwind names (`bg-paper`, `text-ink`), never literal colours.
- Branding (Phase 3 step 5): `src/lib/branding.ts` reads `BRANDING_FILE` once on the server (name, colours, logo, icon; see `config/branding/README.md`), checks it, and `src/instrumentation.ts` stops the server when it is invalid. The root layout writes the colours as CSS variables and passes name and logo to client components through `BrandProvider` (`src/components/Brand.tsx`; `BrandMark` is the header logo or name). `/brand/logo`, `/brand/icon` and `/manifest.webmanifest` are route handlers built from it. Never hard-code the box name in a page; use `useBrand()`.
- App icons (Phase 4 step 1): `src/lib/icons.ts` renders PNGs from the branding icon with `sharp`, once per process: `/brand/icon-192.png`, `/brand/icon-512.png` (purpose `any`), `/brand/icon-maskable.png` (the picture at 80% on `paper`, the Android safe zone) and `/brand/apple-icon.png` (180 px, opaque). The manifest lists only these PNGs. `orientation` stays `any` (WCAG 1.3.4; decided 2026-11-24). `npm run check:pwa` (after `npm run build`, also in CI) starts the standalone build with the built-in and the Attakashaka branding and checks the manifest and every icon.
- Service worker (Phase 4 step 2): hand-written, `src/lib/sw-script.ts` (the rules, as one script string) served by `src/app/sw.js/route.ts`, which adds the version (`.next/BUILD_ID` plus a hash of the branding), the build files to precache (all of `.next/static` except `.woff` and `.map`) and the pages kept from the start (`/`, `/history`, `/login`, `/welcome`). `src/components/ServiceWorker.tsx` registers it in production builds only (`/sw.js` is 404 under `next dev`) and shows "New version available." with Reload when a new worker waits; the worker never calls `skipWaiting` by itself. Kept pages are client pages with no coach data in the HTML; never keep a page whose HTML carries coach data. The worker ignores other origins, `/api/` and RSC requests. `npm run check:pwa` also checks `/sw.js` and that every file and page it lists answers 200.
- Session (Phase 5 step 3): the gateway keeps the session in an httpOnly cookie; this app never holds a token. `src/lib/api.ts` sends every call with `credentials: "include"`, and a 401 on an authenticated call sends the coach to `/login?next=<path>`. `useCoach` learns who is signed in from `getMe` only. The plan stream opens with `new EventSource(url, { withCredentials: true })`; nothing secret goes in a URL. Sign out calls `POST /api/v1/auth/logout` first and clears the saved plans only when that succeeds (offline it shows "Signing out needs a connection."). `dropLegacyToken` removes the `cb.token` older builds kept in localStorage. Never store a token in localStorage, sessionStorage or a non-httpOnly cookie. Open the app on the same host name as `NEXT_PUBLIC_API_URL` (`localhost` with `localhost`), or the SameSite=Strict cookie is not sent.
- Lent key (Phase 5 step 5): `listKeys()` returns `{keys, lentKey}`; `lentKey` (`LentKeyStatus`, never the key) is null when the server lends none, and `inUse` is true when the coach has no key of their own. Wording lives in `src/lib/lent.ts`. Welcome offers "Use the shared key for now"; Capture shows the month's count and, at the cap, the reset day, with Build plan disabled (the gateway answers 429 anyway); Settings shows the same line above the key form.
- Offline plans (Phase 4 step 3): `src/lib/offline.ts` saves a plan in IndexedDB (`coachbuddy-offline`, store `plans`, keyed by `planId`, with the coach id) when the gateway returns it settled, and asks the worker to keep `/plans/<id>` (`keepPageOffline`). Only a newer revision from the gateway replaces a saved copy; up to 100 plans, most recently opened kept; a 404 forgets the plan. `useCoach` keeps the coach from `/auth/me` in localStorage `cb.coach` and uses it, with `offline: true`, only when the gateway cannot be reached. Sign out (once the gateway has dropped the cookie), or another coach signing in, clears the plans, `cb.coach` and the kept plan pages. Showing that saved copy, labelled "the copy saved on this phone", is not a client-side fallback: it is the gateway's own answer from earlier, never built or changed here. Offline, the plan page has no Change or Retry and Share is disabled.
- `src/lib/online.ts`: `useOnline()`. Offline, Capture and the Change sheet say a connection is needed and disable their submit buttons. That note is not a fallback: nothing is built or sent.
- `public/icon.svg`: the built-in icon, used when the branding has none.

---

## 2. UI & Functional Guardrails

1. **A Plan to Read, Not a Live Class Tool**:
   - The app builds a WOD plan the coach reads on the phone. There is no class timer, Floor Mode or screen wake lock (removed in Phase 3); do not add them back.
2. **Look**:
   - The approved "programme sheet" look: Barlow Condensed (headings, times, tier names) and Barlow (text), self-hosted with `@fontsource`; tabular figures; hairline rules instead of cards; square corners.
   - `--accent` is used only for rows about athletes who need attention today (the `today` groups and injuries). Nothing else gets the accent.
   - Tap targets are at least 44 px; the viewport allows zoom.
   - It must work at 200% page zoom and 200% font size (Phase 3 step 6). For a label column beside text use `.pair` (`globals.css`, with `[--side:84px]` and optionally `[--min:10rem]`), not a fixed `grid-cols-[84px_...]`: the text moves under the label when it would get too narrow. For other layouts that must change on small widths use the `narrow:` screen (below 360 CSS px). Do not use `truncate` on text the coach needs to read.
3. **BYOK Vault Safety**:
   - Never store raw LLM API keys in `localStorage` after saving to the vault; send them to `gateway-go` (`:8080`) for AES-256-GCM encryption and display only masked key badges returned by the API.
4. **No Client-Side Fallbacks**:
   - If `gateway-go` (`NEXT_PUBLIC_API_URL`, default `http://localhost:8080`; `/` in the GHCR image, for the same-origin `/api` behind Caddy) is unreachable or returns an error, show the error with a retry action. Never build, preview or store a locally generated plan, API key or share link.
   - The old `api.ts` with its local plan builder was removed in Phase 3 step 3; do not add fallbacks back.

---

## 3. Commands

```bash
# Install dependencies
npm install

# Start development server on :3000
npm run dev

# Type-check and build production bundle
npm run build

# Check the manifest, app icons and service worker on that build
npm run check:pwa
```
