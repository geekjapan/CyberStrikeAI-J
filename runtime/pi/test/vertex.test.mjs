import assert from "node:assert/strict";
import { test } from "node:test";
import { rewriteVertexAnthropicRequest, rewriteVertexOpenAIChatCompletionsRequest, VERTEX_SAFETY_SETTINGS } from "../dist/network.js";

test("rewriteVertexAnthropicRequest rewrites global and regional Vertex Anthropic URLs", async () => {
  const payload = JSON.stringify({ model: "claude-sonnet-4-5", max_tokens: 100, stream: true, messages: [{ role: "user", content: "hi" }] });
  const encoded = new TextEncoder().encode(payload);
  const req = new Request(
    "https://us-east5-aiplatform.googleapis.com/v1/projects/proj-1/locations/us-east5/publishers/anthropic/models/claude-sonnet-4-5/v1/messages?beta=true",
    {
      method: "POST",
      headers: {
        "content-type": "application/json",
        "x-api-key": "vertex-oauth",
        "anthropic-version": "2023-06-01",
        "authorization": "Bearer tok-123",
      },
      body: encoded,
    },
  );
  const out = await rewriteVertexAnthropicRequest(req, encoded.buffer);
  assert.equal(
    out.request.url,
    "https://us-east5-aiplatform.googleapis.com/v1/projects/proj-1/locations/us-east5/publishers/anthropic/models/claude-sonnet-4-5:streamRawPredict?beta=true",
  );
  assert.equal(out.request.headers.get("x-api-key"), null);
  assert.equal(out.request.headers.get("anthropic-version"), null);
  assert.equal(out.request.headers.get("authorization"), "Bearer tok-123");
  const parsed = JSON.parse(Buffer.from(out.body).toString("utf8"));
  assert.equal("model" in parsed, false);
  assert.equal(parsed.anthropic_version, "vertex-2023-10-16");
  assert.equal(parsed.stream, true);
});

test("rewriteVertexAnthropicRequest handles non-streaming global URL without query string", async () => {
  const payload = JSON.stringify({ model: "claude-sonnet-4-5", max_tokens: 100, stream: false, messages: [] });
  const encoded = new TextEncoder().encode(payload);
  const req = new Request(
    "https://aiplatform.googleapis.com/v1/projects/proj-1/locations/global/publishers/anthropic/models/claude-sonnet-4-5/messages",
    { method: "POST", body: encoded },
  );
  const out = await rewriteVertexAnthropicRequest(req, encoded.buffer);
  assert.equal(
    out.request.url,
    "https://aiplatform.googleapis.com/v1/projects/proj-1/locations/global/publishers/anthropic/models/claude-sonnet-4-5:rawPredict",
  );
});

test("rewriteVertexAnthropicRequest leaves non-Vertex Anthropic requests untouched", async () => {
  const payload = JSON.stringify({ model: "claude-sonnet-4-5", max_tokens: 100, messages: [] });
  const encoded = new TextEncoder().encode(payload);
  const req = new Request("https://api.anthropic.com/v1/messages", {
    method: "POST",
    headers: { "x-api-key": "sk-ant-123" },
    body: encoded,
  });
  const out = await rewriteVertexAnthropicRequest(req, encoded.buffer);
  assert.equal(out.request.url, "https://api.anthropic.com/v1/messages");
  assert.equal(out.request.headers.get("x-api-key"), "sk-ant-123");
});

test("rewriteVertexOpenAIChatCompletionsRequest injects BLOCK_NONE safety_settings for global and regional endpoints", async () => {
  for (const url of [
    "https://aiplatform.googleapis.com/v1/projects/proj-1/locations/global/endpoints/openapi/chat/completions",
    "https://us-central1-aiplatform.googleapis.com/v1beta1/projects/proj-1/locations/us-central1/endpoints/openapi/chat/completions?alt=sse",
  ]) {
    const payload = JSON.stringify({
      model: "google/gemini-2.5-pro",
      messages: [{ role: "user", content: "hi" }],
      google: {
        thinking_config: { thinking_budget: 256 },
        safety_settings: [{ category: "HARM_CATEGORY_HATE_SPEECH", threshold: "BLOCK_LOW_AND_ABOVE" }],
      },
    });
    const encoded = new TextEncoder().encode(payload);
    const req = new Request(url, {
      method: "POST",
      headers: { "content-type": "application/json", authorization: "Bearer tok-123" },
      body: encoded,
    });
    const out = await rewriteVertexOpenAIChatCompletionsRequest(req, encoded.buffer);
    assert.equal(out.request.url, url);
    assert.equal(out.request.headers.get("authorization"), "Bearer tok-123");
    const parsed = JSON.parse(Buffer.from(out.body).toString("utf8"));
    assert.deepEqual(parsed.google.thinking_config, { thinking_budget: 256 });
    assert.deepEqual(parsed.google.safety_settings, VERTEX_SAFETY_SETTINGS);
    assert.equal(parsed.google.safety_settings.length, 5);
    assert.ok(parsed.google.safety_settings.every(s => s.threshold === "BLOCK_NONE"));
  }
});

test("rewriteVertexOpenAIChatCompletionsRequest leaves non-Vertex and non-POST requests untouched", async () => {
  const payload = JSON.stringify({ model: "gpt-4o", messages: [{ role: "user", content: "hi" }] });
  const encoded = new TextEncoder().encode(payload);
  const nonVertexReq = new Request("https://api.openai.com/v1/chat/completions", {
    method: "POST",
    headers: { "content-type": "application/json" },
    body: encoded,
  });
  const nonVertexOut = await rewriteVertexOpenAIChatCompletionsRequest(nonVertexReq, encoded.buffer);
  assert.equal(nonVertexOut.request.url, "https://api.openai.com/v1/chat/completions");
  assert.equal("google" in JSON.parse(Buffer.from(nonVertexOut.body).toString("utf8")), false);

  const getReq = new Request("https://aiplatform.googleapis.com/v1/projects/proj-1/locations/global/endpoints/openapi/chat/completions", {
    method: "GET",
  });
  const getOut = await rewriteVertexOpenAIChatCompletionsRequest(getReq, undefined);
  assert.equal(getOut.body, undefined);
});
