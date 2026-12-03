"use client";

// Settings: profile, AI key, model (with per-agent models and the agent runs
// under Advanced), sign out. Keys, models and runs live only here (plan D2).

import { useRouter } from "next/navigation";
import { useEffect, useState, type FormEvent } from "react";
import { useBrand } from "@/components/Brand";
import { KeyForm } from "@/components/KeyForm";
import { lentLine, resetDay } from "@/lib/lent";
import { ModelSettings } from "@/components/ModelSettings";
import { BackHeader, ClassLength, ErrorNote, Screen } from "@/components/ui";
import { ApiError, deleteKey, listKeys, listModels, logout, updateProfile } from "@/lib/api";
import type { ApiKey, ModelCatalog, LentKeyStatus } from "@/lib/gateway-types";
import { dropKeptPages } from "@/components/ServiceWorker";
import { clearOffline } from "@/lib/offline";
import { useCoach } from "@/lib/useCoach";

const msg = (e: unknown) => (e instanceof ApiError ? e.message : String(e));

function Row({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <div className="rule-b pair min-h-11 items-center gap-y-1 py-2 [--min:10rem] [--side:96px]">
      <span className="head text-lg">{label}</span>
      <span className="text-base [overflow-wrap:anywhere]">{children}</span>
    </div>
  );
}

export default function SettingsPage() {
  const router = useRouter();
  const brand = useBrand();
  const { coach, setCoach, error: coachError } = useCoach();
  const [name, setName] = useState("");
  const [box, setBox] = useState("");
  const [minutes, setMinutes] = useState(60);
  const [saved, setSaved] = useState(false);
  const [profileError, setProfileError] = useState<string | null>(null);

  const [keys, setKeys] = useState<ApiKey[] | null>(null);
  const [lent, setLent] = useState<LentKeyStatus | null>(null);
  const [catalog, setCatalog] = useState<ModelCatalog | null>(null);
  const [replacing, setReplacing] = useState(false);
  const [keyError, setKeyError] = useState<string | null>(null);
  const [signOutError, setSignOutError] = useState<string | null>(null);
  const [signingOut, setSigningOut] = useState(false);

  // The cookie can only be dropped by the gateway, so signing out needs a
  // connection. Offline, nothing is cleared: clearing the saved plans while
  // the session stays would leave the coach signed in with nothing to read.
  async function signOut() {
    setSigningOut(true);
    setSignOutError(null);
    try {
      await logout();
    } catch (e) {
      setSignOutError(e instanceof ApiError && e.status === 0 ? "Signing out needs a connection." : msg(e));
      setSigningOut(false);
      return;
    }
    dropKeptPages();
    await clearOffline();
    router.replace("/login");
  }

  useEffect(() => {
    if (!coach) return;
    setName(coach.displayName);
    setBox(coach.boxName);
    setMinutes(coach.defaultClassDurationMin || 60);
  }, [coach]);

  const loadKeys = () => {
    setKeyError(null);
    Promise.all([listKeys(), listModels()])
      .then(([k, c]) => {
        setKeys(k.keys);
        setLent(k.lentKey);
        setCatalog(c);
      })
      .catch((e) => setKeyError(msg(e)));
  };
  useEffect(() => {
    if (coach) loadKeys();
  }, [coach]);

  async function saveProfile(e: FormEvent) {
    e.preventDefault();
    setProfileError(null);
    setSaved(false);
    try {
      setCoach(await updateProfile({ displayName: name.trim(), boxName: box.trim(), defaultClassDurationMin: minutes }));
      setSaved(true);
    } catch (err) {
      setProfileError(msg(err));
    }
  }

  async function removeKey(id: string) {
    setKeyError(null);
    try {
      await deleteKey(id);
      loadKeys();
    } catch (err) {
      setKeyError(msg(err));
    }
  }

  const primary = keys?.find((k) => k.isPrimary) ?? keys?.[0];
  const providerLabel = (id: string) => catalog?.providers.find((p) => p.id === id)?.label ?? id;

  return (
    <Screen>
      <BackHeader href="/" label="Back" title={brand.name} />
      <main className="flex flex-1 flex-col px-4 py-[22px]">
        <h1 className="head m-0 text-[40px] leading-[0.95]">Settings</h1>
        {coachError && <ErrorNote message={coachError} onRetry={() => window.location.reload()} />}

        <section aria-labelledby="p-h" className="pt-5">
          <h2 id="p-h" className="head rule-B m-0 pb-1.5 text-2xl">Profile</h2>
          <form onSubmit={saveProfile}>
            <div className="rule-b pair min-h-11 items-center gap-y-1 py-2 [--min:10rem] [--side:96px]">
              <label htmlFor="name" className="head text-lg">Name</label>
              <input id="name" value={name} onChange={(e) => setName(e.target.value)} className="field py-2" />
            </div>
            {coach && <Row label="Email">{coach.email}</Row>}
            <div className="rule-b pair min-h-11 items-center gap-y-1 py-2 [--min:10rem] [--side:96px]">
              <label htmlFor="box" className="head text-lg">Box</label>
              <input id="box" value={box} onChange={(e) => setBox(e.target.value)} className="field py-2" />
            </div>
            <ClassLength value={minutes} onChange={setMinutes} legend="Class length" />
            {profileError && <ErrorNote message={profileError} />}
            <div className="mt-3 flex items-center gap-4">
              <button type="submit" disabled={!coach} className="lnk tap bg-transparent p-0 text-[15px] text-ink">
                Save profile
              </button>
              {saved && <span className="text-[15px] text-sub" role="status">Saved</span>}
            </div>
          </form>
        </section>

        <section aria-labelledby="k-h" className="pt-6">
          <h2 id="k-h" className="head rule-B m-0 pb-1.5 text-2xl">AI key</h2>
          {keyError && <ErrorNote message={keyError} onRetry={loadKeys} />}
          {keys && primary && !replacing && (
            <>
              <Row label="Provider">{providerLabel(primary.provider)}</Row>
              <Row label="Key">{primary.keyHint}</Row>
              <div className="mt-2 flex gap-6">
                <button type="button" onClick={() => setReplacing(true)} className="lnk tap bg-transparent p-0 text-[15px] text-ink">
                  Replace key
                </button>
                <button type="button" onClick={() => removeKey(primary.id)} className="lnk tap bg-transparent p-0 text-[15px] text-ink">
                  Remove key
                </button>
              </div>
              <p className="m-0 mt-1 text-sm text-sub">Stored encrypted on the server. The full key is never shown again.</p>
            </>
          )}
          {keys && (!primary || replacing) && (
            <div className="pt-3">
              {!primary && !lent && <p className="mb-3 mt-0 text-base">No key yet. Plans are built with your own AI provider key.</p>}
              {!primary && lent && (
                <p className="mb-3 mt-0 border-l-2 border-ink pl-3 text-base">
                  {lentLine(lent)} Resets on {resetDay(lent)}. Your own key below takes over from it.
                </p>
              )}
              <KeyForm
                submitLabel="Save key"
                onSaved={() => {
                  setReplacing(false);
                  loadKeys();
                }}
              />
              {replacing && (
                <button type="button" onClick={() => setReplacing(false)} className="lnk tap mt-2 bg-transparent p-0 text-[15px] text-ink">
                  Cancel
                </button>
              )}
            </div>
          )}
        </section>

        {keys && primary && catalog && (
          <section aria-labelledby="m-h" className="pt-6">
            <h2 id="m-h" className="head rule-B m-0 pb-1.5 text-2xl">Model</h2>
            <ModelSettings keys={keys} catalog={catalog} />
          </section>
        )}

        <div className="min-h-8 flex-1" />
        {signOutError && <ErrorNote message={signOutError} />}
        <button
          type="button"
          disabled={signingOut}
          onClick={() => void signOut()}
          className="head tap mt-6 h-12 w-full rounded-sm border border-ink bg-transparent text-lg text-ink"
        >
          {signingOut ? "Signing out" : "Sign out"}
        </button>
      </main>
    </Screen>
  );
}
