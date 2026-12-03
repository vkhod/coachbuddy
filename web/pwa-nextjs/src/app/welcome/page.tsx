"use client";

import { useEffect, useState } from "react";
import { useRouter } from "next/navigation";
import { KeyForm } from "@/components/KeyForm";
import { listKeys } from "@/lib/api";
import type { LentKeyStatus } from "@/lib/gateway-types";
import { AppHeader, Screen } from "@/components/ui";
import { useCoach } from "@/lib/useCoach";

export default function WelcomePage() {
  const router = useRouter();
  const { coach } = useCoach();
  // The server's lent key, when it has one: the coach may start without a key.
  const [lent, setLent] = useState<LentKeyStatus | null>(null);
  useEffect(() => {
    if (!coach) return;
    listKeys()
      .then(({ lentKey }) => setLent(lentKey?.inUse ? lentKey : null))
      .catch(() => setLent(null));
  }, [coach]);

  return (
    <Screen>
      <AppHeader history={false} settings={false} />
      <main className="flex flex-1 flex-col px-4 py-[22px]">
        <h1 className="head m-0 text-[40px] leading-[0.95]">Welcome, {coach?.displayName || "coach"}</h1>
        <p className="mb-0 mt-2 text-base text-sub">One step before your first plan.</p>
        <ol className="m-0 mt-4 list-none border-t-2 border-ink p-0">
          <li className="rule-b grid grid-cols-[28px_1fr_auto] items-baseline py-3">
            <span className="head text-xl">1</span>
            <span className="text-base">Account created</span>
            <span className="head text-base text-sub">Done</span>
          </li>
          <li className="rule-b grid grid-cols-[28px_1fr] items-baseline py-3">
            <span className="head text-xl">2</span>
            <div>
              <span className="head block text-xl">Add your AI key</span>
              <span className="text-[15px] text-sub">
                Plans are built with your own AI provider key. It is stored encrypted and only ever shown masked.
              </span>
            </div>
          </li>
        </ol>
        <div className="pt-4">
          <KeyForm submitLabel="Save key and continue" onSaved={() => router.replace("/")} />
        </div>
        {lent && (
          <div className="mt-6 border-t-2 border-ink pt-4">
            <h2 className="head m-0 text-xl">No key yet?</h2>
            <p className="mb-3 mt-1 text-[15px] text-sub">
              Start with the shared {lent.providerLabel} key: up to {lent.monthlyPlans} new plans a month. Add your own key
              any time in Settings.
            </p>
            <button type="button" onClick={() => router.replace("/")} className="head tap h-12 w-full rounded-sm border border-ink bg-transparent text-lg text-ink">
              Use the shared key for now
            </button>
          </div>
        )}
      </main>
    </Screen>
  );
}
