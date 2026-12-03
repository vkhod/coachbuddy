// Client for gateway-go. Every call either returns what the gateway sent or
// throws ApiError with the gateway's reason. Nothing is built locally when a
// call fails (AGENTS.md: no client-side fallbacks).

import type { CreatePlanRequest } from "./contract/create-plan.request";
import type { Plan } from "./contract/plan";
import type { PlanRevision } from "./contract/plan-revision";
import type {
  AgentPref,
  AgentRunsRecord,
  ApiKey,
  AuthResponse,
  Coach,
  CreatePlanResponse,
  ModelCatalog,
  ShareLink, LentKeyStatus } from "./gateway-types";

export const API_BASE = (process.env.NEXT_PUBLIC_API_URL || "http://localhost:8080").replace(/\/$/, "");

export class ApiError extends Error {
  constructor(
    readonly status: number,
    message: string,
  ) {
    super(message);
  }
}

type Options = { method?: string; body?: unknown; auth?: boolean };

async function request<T>(path: string, { method = "GET", body, auth = true }: Options = {}): Promise<T> {
  const headers: Record<string, string> = {};
  if (body !== undefined) headers["Content-Type"] = "application/json";
  let res: Response;
  try {
    res = await fetch(`${API_BASE}${path}`, {
      method,
      headers,
      body: body === undefined ? undefined : JSON.stringify(body),
      cache: "no-store",
      // The session cookie (httpOnly, set by the gateway) goes with every call.
      credentials: "include",
    });
  } catch {
    throw new ApiError(0, "Could not reach the server. Check the connection and try again.");
  }
  const text = await res.text();
  let data: unknown = null;
  try {
    data = text ? JSON.parse(text) : null;
  } catch {
    data = null;
  }
  if (!res.ok) {
    const body = data as { error?: unknown } | null;
    const reason = typeof body?.error === "string" && body.error ? body.error : `The server answered ${res.status}.`;
    if (res.status === 401 && auth) {
      if (typeof window !== "undefined" && !window.location.pathname.startsWith("/login")) {
        const next = encodeURIComponent(window.location.pathname);
        window.location.assign(`/login?next=${next}`);
      }
    }
    throw new ApiError(res.status, reason);
  }
  return data as T;
}

// --- Auth and profile ---

export const login = (email: string, password: string) =>
  request<AuthResponse>("/api/v1/auth/login", { method: "POST", body: { email, password }, auth: false });

export const register = (body: {
  inviteCode: string;
  email: string;
  password: string;
  displayName: string;
  boxName: string;
  defaultClassDurationMin: number;
}) => request<AuthResponse>("/api/v1/auth/register", { method: "POST", body, auth: false });

/** Ends the session: the gateway drops the cookie. Needs a connection. */
export const logout = () => request<unknown>("/api/v1/auth/logout", { method: "POST", auth: false });

export const getMe = () => request<{ coach: Coach }>("/api/v1/auth/me").then((r) => r.coach);

export const updateProfile = (body: { displayName: string; boxName: string; defaultClassDurationMin: number }) =>
  request<{ coach: Coach }>("/api/v1/auth/profile", { method: "PUT", body }).then((r) => r.coach);

// --- Keys and models ---

/** The coach's own keys, and the server's lent key status (null when there is none). */
export const listKeys = () =>
  request<{ keys: ApiKey[] | null; lentKey?: LentKeyStatus | null }>("/api/v1/settings/keys").then((r) => ({
    keys: r.keys ?? [],
    lentKey: r.lentKey ?? null,
  }));

export const saveKey = (provider: string, apiKey: string) =>
  request<{ key: ApiKey }>("/api/v1/settings/keys", {
    method: "POST",
    body: { provider, apiKey, isPrimary: true },
  }).then((r) => r.key);

export const deleteKey = (id: string) => request<unknown>(`/api/v1/settings/keys/${id}`, { method: "DELETE" });

export const listModels = () => request<ModelCatalog>("/api/v1/settings/models");

export const getAgentPrefs = () => request<{ preferences: AgentPref[] }>("/api/v1/settings/agents").then((r) => r.preferences);

/** Saves the given roles only; an empty modelIdentifier clears that role's choice. */
export const saveAgentPrefs = (preferences: Pick<AgentPref, "agentRole" | "provider" | "modelIdentifier">[]) =>
  request<{ preferences: AgentPref[] }>("/api/v1/settings/agents", { method: "PUT", body: { preferences } }).then((r) => r.preferences);

export const listAgentRuns = (limit = 20) =>
  request<{ runs: AgentRunsRecord[] }>(`/api/v1/settings/runs?limit=${limit}`).then((r) => r.runs);

// --- Plans ---

export const createPlan = (body: CreatePlanRequest) =>
  request<CreatePlanResponse>("/api/v1/plans", { method: "POST", body });

export const listPlans = () => request<{ plans: Plan[] }>("/api/v1/plans").then((r) => r.plans);

export const getPlan = (id: string) => request<{ plan: Plan }>(`/api/v1/plans/${id}`).then((r) => r.plan);

export const deletePlan = (id: string) => request<unknown>(`/api/v1/plans/${id}`, { method: "DELETE" });

export const listRevisions = (id: string) =>
  request<{ current: number; revisions: PlanRevision[] }>(`/api/v1/plans/${id}/revisions`);

/** SSE URL for a plan's events. Open it with `{ withCredentials: true }` so the
 * session cookie is sent; nothing secret is in the URL. */
export function planEventsUrl(id: string): string {
  return `${API_BASE}/api/v1/plans/${id}/events`;
}

// --- Sharing ---

export const createShare = (planId: string, includeCoachNotes: boolean) =>
  request<ShareLink>(`/api/v1/plans/${planId}/share`, { method: "POST", body: { includeCoachNotes } });

export const resolveShare = (code: string) =>
  request<{ share: ShareLink; plan: Partial<Plan> }>(`/api/v1/share/${encodeURIComponent(code)}`, { auth: false });

// --- Refinement and versions ---

export type RefinableSection = "warmup" | "parts" | "injuries" | "timeline";

export const regenerateSection = (planId: string, section: RefinableSection, instruction: string) =>
  request<CreatePlanResponse>(`/api/v1/plans/${planId}/sections/${section}/regenerate`, {
    method: "POST",
    body: { instruction },
  });

export const getRevision = (planId: string, n: number) =>
  request<{ revision: number; plan: Plan }>(`/api/v1/plans/${planId}/revisions/${n}`);

export const restoreRevision = (planId: string, n: number) =>
  request<{ plan: Plan }>(`/api/v1/plans/${planId}/revisions/${n}/restore`, { method: "POST", body: {} }).then((r) => r.plan);
