import { readFileSync } from 'node:fs';

// This hook belongs only to MemoryCore. It never intercepts an Agent's traffic.
export function createExtractionFetch(upstream, config, log = () => {}) {
  const endpoint = config.baseUrl.replace(/\/$/, '') + '/chat/completions';
  let fallbackUntil = 0;
  return async (input, init) => {
    const request = new Request(input instanceof Request ? input.clone() : input, init);
    if (request.url !== endpoint || request.method !== 'POST') return upstream(input, init);
    let body;
    try { body = JSON.parse(await request.clone().text()); }
    catch { return upstream(input, init); }
    if (body.model !== config.primaryModel) return upstream(input, init);
    if (request.signal.aborted) throw request.signal.reason;

    const personaBudget = request.headers.get('x-local-persona-budget');
    async function send(model, timeoutMs, limits = {}) {
      const headers = new Headers(request.headers);
      headers.delete('content-length');
      headers.delete('x-local-persona-budget');
      const signal = AbortSignal.any([request.signal, AbortSignal.timeout(timeoutMs)]);
      if (personaBudget === 'text' && model === 'deepseek-v4-flash') {
        limits = { ...limits, thinking: { type: 'disabled' } };
      }
      return upstream(new Request(request, {
        headers, signal, body: JSON.stringify({ ...body, ...limits, model }),
      }));
    }
    // Cap fallback output so a slow fallback cannot bill a full llm.maxTokens completion.
    function fallbackLimits() {
      const cap = config.fallbackMaxTokens;
      if (!cap) return {};
      const keys = ['max_tokens', 'max_completion_tokens'].filter((key) => body[key] != null);
      if (!keys.length) return { max_tokens: cap };
      return Object.fromEntries(keys.map((key) => [key, Math.min(body[key], cap)]));
    }
    function sendFallback() {
      return send(config.fallbackModel, config.fallbackTimeoutMs, fallbackLimits());
    }
    if (Date.now() < fallbackUntil) return sendFallback();

    let response;
    let reason;
    try {
      response = await send(config.primaryModel, config.primaryTimeoutMs);
      if (response.ok) {
        if (!body.stream && response.headers.get('content-type')?.includes('application/json')) {
          const data = await response.clone().json();
          if (data.error || !Array.isArray(data.choices) || !data.choices.length) reason = 'invalid_response';
        }
        if (!reason) return response;
      } else {
        if (personaBudget && (response.status === 400 || response.status === 413)) {
          const message = await response.clone().text();
          if (/prompt exceeds max length|context_length_exceeded|maximum context length|context window exceeded/i.test(message)) {
            log("[extraction-failover] context limit; returning to caller for smaller input");
            return response;
          }
        }
        reason = `http_${response.status}`;
      }
    } catch (error) {
      if (request.signal.aborted) throw error;
      reason = error?.name === 'TimeoutError' ? 'timeout' : 'network_error';
    }
    if (request.signal.aborted) throw request.signal.reason;
    await response?.body?.cancel().catch(() => {});
    fallbackUntil = Date.now() + (config.cooldownMs ?? 60000);
    log(`[extraction-failover] ${config.primaryModel} -> ${config.fallbackModel}; reason=${reason}`);
    // Retry only this HTTP completion request; previously executed tools are not rerun.
    return sendFallback();
  };
}

if (process.env.TDAI_EXTRACTION_FAILOVER_CONFIG) {
  const config = JSON.parse(readFileSync(process.env.TDAI_EXTRACTION_FAILOVER_CONFIG, 'utf8'));
  globalThis.fetch = createExtractionFetch(globalThis.fetch.bind(globalThis), config, console.warn);
  console.info(`[extraction-failover] enabled: ${config.primaryModel} -> ${config.fallbackModel}`);
}
