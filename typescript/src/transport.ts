export interface AlfOptions {
  /** A token (`sat_…`) from Settings → Tokens. Default: the ALF_TOKEN environment variable. */
  token?: string;
  /** Default: the ALF_API_URL environment variable, or https://api.runalf.com. */
  baseUrl?: string;
  /** How long one request may take, in milliseconds. Default 120000. */
  timeoutMs?: number;
  /** How often a request that is safe to send again is tried again. Default 2. */
  maxRetries?: number;
  /** Another fetch, for a proxy or for tests. */
  fetch?: typeof fetch;
}

export interface RequestOptions {
  signal?: AbortSignal;
  /** For this request instead of the client's own. */
  timeoutMs?: number;
}

/** Anything the API or a tool refused, with the API's own words. */
export class AlfError extends Error {
  override name = "AlfError";
  /** The HTTP status, or null when a tool refused (tools say why in words only). */
  readonly status: number | null;
  /** What went wrong, for a program: `not_found`, `validation_error`, `tool_error`, … */
  readonly code: string;
  /** More about it, where there is more: for a 422, each field and what's wrong with it. */
  readonly details: unknown;
  constructor(message: string, info: { status?: number | null; code: string; details?: unknown }) {
    super(message);
    this.status = info.status ?? null;
    this.code = info.code;
    this.details = info.details;
  }
}

const env = (name: string): string | undefined => (globalThis as { process?: { env?: Record<string, string | undefined> } }).process?.env?.[name] || undefined;

interface Send {
  body?: unknown;
  query?: Record<string, unknown>;
  options?: RequestOptions;
}

export class Transport {
  private readonly token: string;
  private readonly baseUrl: string;
  private readonly timeoutMs: number;
  private readonly maxRetries: number;
  private readonly fetch: typeof fetch;
  private rpcId = 0;

  constructor(options: AlfOptions = {}) {
    const token = options.token ?? env("ALF_TOKEN");
    if (!token) throw new AlfError("No token: pass { token } or set ALF_TOKEN", { code: "no_token" });
    this.token = token;
    this.baseUrl = (options.baseUrl ?? env("ALF_API_URL") ?? "https://api.runalf.com").replace(/\/+$/, "");
    this.timeoutMs = options.timeoutMs ?? 120_000;
    this.maxRetries = options.maxRetries ?? 2;
    this.fetch = options.fetch ?? ((...a) => globalThis.fetch(...a));
  }

  async request<R>(method: string, path: string, { body, query, options }: Send): Promise<R> {
    const url = new URL(this.baseUrl + path);
    for (const [k, v] of Object.entries(query ?? {})) {
      if (v !== undefined && v !== null) url.searchParams.set(k, String(v));
    }
    const res = await this.send(method, url, body, method === "GET", options);
    if (res.status === 204) return undefined as R;
    const text = await res.text();
    if (!isJson(res)) return text as R; // Also when it's empty: a log with nothing in it yet.
    return (text ? JSON.parse(text) : undefined) as R;
  }

  async tool<R>(name: string, args: Record<string, unknown>, how: { readOnly?: boolean; text?: boolean }, options?: RequestOptions): Promise<R> {
    const rpc = { jsonrpc: "2.0", id: ++this.rpcId, method: "tools/call", params: { name, arguments: args } };
    const res = await this.send("POST", new URL(`${this.baseUrl}/mcp`), rpc, !!how.readOnly, options);
    const answer = (await res.json()) as {
      error?: { code: number; message: string };
      result?: { isError?: boolean; content: { type: string; text?: string }[] };
    };
    if (answer.error) throw new AlfError(answer.error.message, { code: "mcp_error", details: answer.error });
    const text = (answer.result?.content ?? []).map((c) => c.text ?? "").join("");
    if (answer.result?.isError) throw new AlfError(text, { code: "tool_error" });
    if (how.text) return text as R;
    try {
      return JSON.parse(text) as R;
    } catch {
      return text as R;
    }
  }

  /**
   * Sends a request, again where that can't do a thing twice: after a 429 (it was turned away),
   * and for reads also after a lost connection or a gateway error.
   */
  private async send(method: string, url: URL, body: unknown, safe: boolean, options: RequestOptions = {}): Promise<Response> {
    for (let attempt = 0; ; attempt++) {
      const timeout = AbortSignal.timeout(options.timeoutMs ?? this.timeoutMs);
      let res: Response;
      try {
        res = await this.fetch(url, {
          method,
          headers: {
            authorization: `Bearer ${this.token}`,
            accept: "application/json, text/event-stream;q=0.9, */*;q=0.8",
            ...(body === undefined ? {} : { "content-type": "application/json" }),
          },
          body: body === undefined ? undefined : JSON.stringify(body),
          signal: options.signal ? AbortSignal.any([options.signal, timeout]) : timeout,
        });
      } catch (err) {
        if (options.signal?.aborted) throw err;
        if (safe && attempt < this.maxRetries) {
          await pause(attempt);
          continue;
        }
        const late = timeout.aborted;
        throw new AlfError(late ? `${method} ${url.pathname} took too long (over ${(options.timeoutMs ?? this.timeoutMs) / 1000} s)` : `Couldn't reach ${url.origin}: ${reason(err)}`, { code: late ? "timeout" : "connection_error", details: err });
      }
      if (res.ok) return res;
      const again = res.status === 429 || (safe && [502, 503, 504].includes(res.status));
      if (again && attempt < this.maxRetries) {
        // Not waited for: a body read elsewhere too never says it is cancelled.
        res.body?.cancel().catch(() => {});
        await pause(attempt, res.headers.get("retry-after"));
        continue;
      }
      throw await refused(res);
    }
  }
}

/** An id as part of a path. An empty one, or "..", would make it another endpoint's path; one with
 *  a space in it is some other argument in the wrong place. */
export function segment(value: string, name: string): string {
  if (typeof value !== "string" || !value || value === "." || value === ".." || /\s/.test(value)) throw new AlfError(`${name} isn't an id: ${JSON.stringify(value) ?? "undefined"}`, { code: "invalid_argument" });
  return encodeURIComponent(value);
}

const isJson = (res: Response) => (res.headers.get("content-type") ?? "").includes("json");
const reason = (err: unknown) => {
  const cause = (err as { cause?: { message?: string } }).cause;
  return cause?.message || (err as Error).message;
};

/** What's wrong with which field, a line each: a 422's details as { formErrors, fieldErrors }. */
function wrongFields(details: unknown): string {
  const { formErrors, fieldErrors } = (details ?? {}) as { formErrors?: unknown; fieldErrors?: unknown };
  const lines = Array.isArray(formErrors) ? formErrors.map(String) : [];
  if (fieldErrors && typeof fieldErrors === "object") {
    for (const [field, wrong] of Object.entries(fieldErrors)) lines.push(`${field}: ${Array.isArray(wrong) ? wrong.join("; ") : String(wrong)}`);
  }
  return lines.map((l) => `\n  ${l}`).join("");
}

async function refused(res: Response): Promise<AlfError> {
  const text = await res.text();
  try {
    const { error } = JSON.parse(text) as { error: { code?: string | number; message: string; details?: unknown } };
    if (error?.message) return new AlfError(error.message + wrongFields(error.details), { status: res.status, code: typeof error.code === "string" ? error.code : `http_${res.status}`, details: error.details });
  } catch {
    // Not the API's own answer: a gateway's page, say.
  }
  return new AlfError(`The API answered ${res.status}${res.statusText && ` ${res.statusText}`}, without saying why`, { status: res.status, code: `http_${res.status}`, details: text });
}

function pause(attempt: number, retryAfter?: string | null): Promise<void> {
  const asked = Number(retryAfter);
  const ms = retryAfter && Number.isFinite(asked) ? Math.min(asked, 60) * 1000 : 500 * 2 ** attempt;
  return new Promise((r) => setTimeout(r, ms));
}
