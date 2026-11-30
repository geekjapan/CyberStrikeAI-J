import { EnvHttpProxyAgent, install, setGlobalDispatcher } from "undici";

// Model credentials may use arbitrary custom header names. Fetch's default
// redirect handling only protects selected standard headers, so the isolated
// worker follows redirects explicitly and only within the original origin.
const redirects = new Set([301, 302, 303, 307, 308]);

function blocked(message: string): Response {
  return new Response(JSON.stringify({ error: { type: "invalid_request_error", message: "Local model transport: " + message } }),
    { status: 400, headers: { "Content-Type": "application/json" } });
}

const vertexAnthropicMessagesRe = /^https:\/\/(?:[a-z0-9-]+-)?aiplatform\.googleapis\.com\/v1\/projects\/[^/]+\/locations\/[^/]+\/publishers\/anthropic\/models\/[^/]+\/(?:v1\/)?messages(?:\?.*)?$/;
const vertexOpenAIChatCompletionsRe = /^https:\/\/(?:[a-z0-9-]+-)?aiplatform\.googleapis\.com\/v1(?:beta1)?\/projects\/[^/]+\/locations\/[^/]+\/endpoints\/openapi\/chat\/completions(?:\?.*)?$/;

export const VERTEX_SAFETY_SETTINGS = [
  { category: "HARM_CATEGORY_HATE_SPEECH", threshold: "BLOCK_NONE" },
  { category: "HARM_CATEGORY_DANGEROUS_CONTENT", threshold: "BLOCK_NONE" },
  { category: "HARM_CATEGORY_HARASSMENT", threshold: "BLOCK_NONE" },
  { category: "HARM_CATEGORY_SEXUALLY_EXPLICIT", threshold: "BLOCK_NONE" },
  { category: "HARM_CATEGORY_CIVIC_INTEGRITY", threshold: "BLOCK_NONE" },
] as const;

export async function rewriteVertexOpenAIChatCompletionsRequest(request: Request, body: ArrayBuffer | undefined): Promise<{ request: Request; body: ArrayBuffer | undefined }> {
  if (!body || request.method !== "POST" || !vertexOpenAIChatCompletionsRe.test(request.url)) {
    return { request, body };
  }
  let parsed: unknown;
  try {
    parsed = JSON.parse(Buffer.from(body).toString("utf8"));
  } catch {
    return { request, body };
  }
  if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) {
    return { request, body };
  }
  const payload = parsed as Record<string, unknown>;
  const existingGoogle = payload.google && typeof payload.google === "object" && !Array.isArray(payload.google)
    ? (payload.google as Record<string, unknown>)
    : {};
  payload.google = {
    ...existingGoogle,
    safety_settings: VERTEX_SAFETY_SETTINGS.map(s => ({ ...s })),
  };
  const encoded = Buffer.from(JSON.stringify(payload), "utf8");
  const nextBody = encoded.buffer.slice(encoded.byteOffset, encoded.byteOffset + encoded.byteLength);
  const headers = new Headers(request.headers);
  headers.set("content-length", String(encoded.byteLength));
  return {
    request: new Request(request.url, { method: request.method, headers, body: nextBody, signal: request.signal, redirect: "manual" }),
    body: nextBody,
  };
}

export async function rewriteVertexAnthropicRequest(request: Request, body: ArrayBuffer | undefined): Promise<{ request: Request; body: ArrayBuffer | undefined }> {
  if (!body || request.method !== "POST" || !vertexAnthropicMessagesRe.test(request.url)) {
    return { request, body };
  }
  const parsed = JSON.parse(Buffer.from(body).toString("utf8")) as Record<string, unknown>;
  const stream = Boolean(parsed.stream);
  delete parsed.model;
  parsed.anthropic_version = "vertex-2023-10-16";
  const encoded = Buffer.from(JSON.stringify(parsed), "utf8");
  const nextBody = encoded.buffer.slice(encoded.byteOffset, encoded.byteOffset + encoded.byteLength);
  const nextUrl = request.url.replace(/\/(?:v1\/)?messages(\?.*)?$/, `:${stream ? "streamRawPredict" : "rawPredict"}$1`);
  const headers = new Headers(request.headers);
  headers.delete("x-api-key");
  headers.delete("anthropic-version");
  headers.set("content-length", String(encoded.byteLength));
  return {
    request: new Request(nextUrl, { method: request.method, headers, body: nextBody, signal: request.signal, redirect: "manual" }),
    body: nextBody,
  };
}

async function modelFetch(upstreamFetch: typeof fetch, input: string | URL | Request, init?: RequestInit): Promise<Response> {
  let request = new Request(input, { ...init, redirect: "manual" });
  const origin = new URL(request.url).origin;
  let body = request.body ? await request.clone().arrayBuffer() : undefined;
  ({ request, body } = await rewriteVertexAnthropicRequest(request, body));
  ({ request, body } = await rewriteVertexOpenAIChatCompletionsRequest(request, body));
  for (let hop = 0; hop <= 10; hop++) {
    const response = await upstreamFetch(request);
    if (!redirects.has(response.status)) return response;
    const location = response.headers.get("location");
    if (!location) return response;
    const target = new URL(location, request.url);
    await response.body?.cancel();
    if (target.origin !== origin) return blocked("cross-origin redirect blocked; use the final trusted model endpoint");
    if (hop === 10) return blocked("redirect limit exceeded");
    const dropBody = response.status === 303 || ((response.status === 301 || response.status === 302) && request.method === "POST");
    const method = dropBody && request.method !== "HEAD" ? "GET" : request.method;
    const headers = new Headers(request.headers);
    if (dropBody) { headers.delete("content-type"); headers.delete("content-length"); }
    request = new Request(target, { method, headers, body: method === "GET" || method === "HEAD" ? undefined : body,
      signal: request.signal, redirect: "manual" });
  }
  return blocked("redirect limit exceeded");
}

export function installModelFetchPolicy(): void {
  setGlobalDispatcher(new EnvHttpProxyAgent({
    allowH2: false,
    proxyTunnel: true,
    headersTimeout: 300_000,
    bodyTimeout: 300_000,
    connect: { autoSelectFamilyAttemptTimeout: 2_000 },
  }));
  // The Pi SDK does not run its CLI dispatcher setup. Install npm Undici's
  // fetch and matching web types before wrapping fetch for the model SDKs.
  install();
  const upstreamFetch = globalThis.fetch;
  globalThis.fetch = (input, init) => modelFetch(upstreamFetch, input, init);
}
