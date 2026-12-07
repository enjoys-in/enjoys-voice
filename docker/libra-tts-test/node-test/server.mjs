import { randomUUID } from "node:crypto";
import { createServer } from "node:http";
import { mkdir, readFile, writeFile } from "node:fs/promises";
import path from "node:path";
import { fileURLToPath } from "node:url";

const directory = path.dirname(fileURLToPath(import.meta.url));
const outputDirectory = path.join(directory, "output");
const pagePath = path.join(directory, "index.html");
const ttsUrl = process.env.LIBRA_TTS_URL ?? "http://127.0.0.1:8090/v1/audio/speech";
const port = Number(process.env.LIBRA_TEST_PORT ?? 8091);
const sampleRate = 24_000;
const bytesPerSample = 2;
const maxRequestBytes = 32 * 1024;
const maxPcmBytes = 32 * 1024 * 1024;
const voices = new Set(["nina", "sofia", "aliya", "omar", "jon", "bob", "maya", "sam"]);

class HttpError extends Error {
  constructor(status, message) {
    super(message);
    this.status = status;
  }
}

function jsonResponse(response, status, value) {
  response.writeHead(status, { "content-type": "application/json; charset=utf-8" });
  response.end(JSON.stringify(value));
}

async function readJsonRequest(request) {
  const chunks = [];
  let length = 0;

  for await (const chunk of request) {
    length += chunk.length;
    if (length > maxRequestBytes) {
      throw new HttpError(413, "Request body is too large.");
    }
    chunks.push(chunk);
  }

  try {
    return JSON.parse(Buffer.concat(chunks).toString("utf8"));
  } catch {
    throw new HttpError(400, "Request body must be valid JSON.");
  }
}

async function* readSseEvents(body) {
  const decoder = new TextDecoder();
  let pending = "";

  for await (const chunk of body) {
    pending += decoder.decode(chunk, { stream: true });
    pending = pending.replace(/\r\n/g, "\n");
    let boundary;

    while ((boundary = pending.indexOf("\n\n")) !== -1) {
      const block = pending.slice(0, boundary);
      pending = pending.slice(boundary + 2);
      const data = block
        .split("\n")
        .filter((line) => line.startsWith("data:"))
        .map((line) => line.slice(5).trimStart())
        .join("\n");
      if (data) yield data;
    }
  }

  pending += decoder.decode();
  const data = pending
    .split("\n")
    .filter((line) => line.startsWith("data:"))
    .map((line) => line.slice(5).trimStart())
    .join("\n");
  if (data) yield data;
}

function writeSse(response, event) {
  const line = `data: ${JSON.stringify(event)}\n\n`;
  if (response.destroyed) {
    return Promise.reject(new Error("Browser disconnected."));
  }
  if (response.write(line)) return Promise.resolve();

  return new Promise((resolve, reject) => {
    const cleanup = () => {
      response.off("drain", onDrain);
      response.off("close", onClose);
      response.off("error", onError);
    };
    const onDrain = () => {
      cleanup();
      resolve();
    };
    const onClose = () => {
      cleanup();
      reject(new Error("Browser disconnected."));
    };
    const onError = (error) => {
      cleanup();
      reject(error);
    };

    response.once("drain", onDrain);
    response.once("close", onClose);
    response.once("error", onError);
  });
}

function makeWav(pcm) {
  const header = Buffer.alloc(44);
  const byteRate = sampleRate * bytesPerSample;

  header.write("RIFF", 0);
  header.writeUInt32LE(36 + pcm.length, 4);
  header.write("WAVE", 8);
  header.write("fmt ", 12);
  header.writeUInt32LE(16, 16);
  header.writeUInt16LE(1, 20);
  header.writeUInt16LE(1, 22);
  header.writeUInt32LE(sampleRate, 24);
  header.writeUInt32LE(byteRate, 28);
  header.writeUInt16LE(bytesPerSample, 32);
  header.writeUInt16LE(16, 34);
  header.write("data", 36);
  header.writeUInt32LE(pcm.length, 40);

  return Buffer.concat([header, pcm]);
}

async function handleTts(request, response) {
  const body = await readJsonRequest(request);
  const text = typeof body.text === "string" ? body.text.trim() : "";
  const voice = typeof body.voice === "string" ? body.voice : "nina";

  if (!text) throw new HttpError(400, "Enter text to synthesize.");
  if (text.length > 10_000) throw new HttpError(400, "Text must be 10,000 characters or fewer.");
  if (!voices.has(voice)) throw new HttpError(400, "Choose one of the listed Libra voices.");

  const requestId = randomUUID();
  const startedAt = performance.now();
  const controller = new AbortController();
  let responseFinished = false;
  const pcmChunks = [];
  let pcmBytes = 0;
  let chunkCount = 0;
  let firstAudioMs = null;

  request.on("aborted", () => controller.abort());
  response.on("close", () => {
    if (!responseFinished) controller.abort();
  });

  try {
    const upstream = await fetch(ttsUrl, {
      method: "POST",
      headers: {
        accept: "text/event-stream",
        "content-type": "application/json",
      },
      body: JSON.stringify({
        model: "libra-tts",
        input: text,
        voice,
        response_format: "pcm",
        stream_format: "sse",
      }),
      signal: controller.signal,
    });

    if (!upstream.ok) {
      const details = (await upstream.text()).slice(0, 2_000);
      throw new Error(`Libra-TTS returned HTTP ${upstream.status}: ${details}`);
    }
    if (!upstream.body) throw new Error("Libra-TTS returned an empty response stream.");

    response.writeHead(200, {
      "cache-control": "no-cache, no-transform",
      "connection": "keep-alive",
      "content-type": "text/event-stream; charset=utf-8",
      "x-accel-buffering": "no",
    });
    response.flushHeaders();
    console.log(`[start] ${requestId} voice=${voice} chars=${text.length}`);

    for await (const data of readSseEvents(upstream.body)) {
      if (data === "[DONE]") continue;

      let event;
      try {
        event = JSON.parse(data);
      } catch {
        throw new Error("Libra-TTS sent malformed SSE JSON.");
      }

      if (event.type === "error") {
        throw new Error(event.error?.message ?? "Libra-TTS reported a generation error.");
      }
      if (event.type !== "speech.audio.delta") continue;
      if (typeof event.audio !== "string") {
        throw new Error("Libra-TTS audio event did not contain base64 PCM.");
      }

      const pcm = Buffer.from(event.audio, "base64");
      if (pcm.length === 0 || pcm.length % bytesPerSample !== 0) {
        throw new Error("Libra-TTS returned an empty or invalid PCM chunk.");
      }
      pcmBytes += pcm.length;
      if (pcmBytes > maxPcmBytes) {
        throw new Error("Generated audio exceeded the 32 MiB test limit.");
      }

      chunkCount++;
      pcmChunks.push(pcm);
      const elapsedMs = Math.round(performance.now() - startedAt);
      if (firstAudioMs === null) firstAudioMs = elapsedMs;
      const chunkAudioMs = Math.round((pcm.length / (sampleRate * bytesPerSample)) * 1_000);

      console.log(
        `[chunk] ${requestId} #${chunkCount} bytes=${pcm.length} audioMs=${chunkAudioMs} elapsedMs=${elapsedMs}`,
      );
      await writeSse(response, {
        type: "chunk",
        sequence: chunkCount,
        audio: event.audio,
        bytes: pcm.length,
        chunkAudioMs,
        elapsedMs,
      });
    }

    if (chunkCount === 0) throw new Error("Libra-TTS completed without returning audio chunks.");

    const pcm = Buffer.concat(pcmChunks, pcmBytes);
    const wav = makeWav(pcm);
    const filename = `libra-${Date.now()}-${requestId}.wav`;
    await mkdir(outputDirectory, { recursive: true });
    await writeFile(path.join(outputDirectory, filename), wav);

    const elapsedMs = Math.round(performance.now() - startedAt);
    const audioMs = Math.round((pcmBytes / (sampleRate * bytesPerSample)) * 1_000);
    const rtf = Number((elapsedMs / audioMs).toFixed(2));
    console.log(
      `[done] ${requestId} chunks=${chunkCount} firstAudioMs=${firstAudioMs} audioMs=${audioMs} elapsedMs=${elapsedMs} rtf=${rtf}`,
    );

    await writeSse(response, {
      type: "done",
      filename,
      chunks: chunkCount,
      firstAudioMs,
      audioMs,
      elapsedMs,
      rtf,
    });
    responseFinished = true;
    response.end();
  } catch (error) {
    if (controller.signal.aborted) {
      console.log(`[cancelled] ${requestId}`);
      return;
    }

    const message = error instanceof Error ? error.message : String(error);
    console.error(`[error] ${requestId} ${message}`);
    if (!response.headersSent) {
      jsonResponse(response, 502, { error: message });
    } else if (!response.destroyed) {
      await writeSse(response, { type: "error", message });
      responseFinished = true;
      response.end();
    }
  }
}

async function handleRequest(request, response) {
  const url = new URL(request.url ?? "/", "http://127.0.0.1");

  if (request.method === "GET" && url.pathname === "/") {
    const html = await readFile(pagePath);
    response.writeHead(200, { "content-type": "text/html; charset=utf-8" });
    response.end(html);
    return;
  }

  if (request.method === "GET" && url.pathname === "/api/health") {
    const upstream = await fetch(new URL("/health", ttsUrl), {
      signal: AbortSignal.timeout(3_000),
    });
    if (!upstream.ok) throw new Error(`Libra-TTS health check returned HTTP ${upstream.status}.`);
    response.writeHead(200, { "content-type": "application/json; charset=utf-8" });
    response.end(JSON.stringify(await upstream.json()));
    return;
  }

  if (request.method === "GET" && url.pathname.startsWith("/files/")) {
    const filename = decodeURIComponent(url.pathname.slice("/files/".length));
    if (!/^libra-[a-z0-9-]+\.wav$/i.test(filename)) {
      throw new HttpError(404, "Audio file not found.");
    }
    const audio = await readFile(path.join(outputDirectory, filename));
    response.writeHead(200, {
      "content-disposition": `attachment; filename="${filename}"`,
      "content-type": "audio/wav",
    });
    response.end(audio);
    return;
  }

  if (request.method === "POST" && url.pathname === "/api/tts") {
    await handleTts(request, response);
    return;
  }

  throw new HttpError(404, "Not found.");
}

const server = createServer((request, response) => {
  void handleRequest(request, response).catch((error) => {
    if (response.destroyed || response.writableEnded) return;
    const status = error instanceof HttpError ? error.status : 500;
    const message = error instanceof Error ? error.message : String(error);
    if (status >= 500) console.error(`[http-error] ${message}`);

    if (response.headersSent) {
      void writeSse(response, { type: "error", message }).then(() => response.end()).catch((writeError) => {
        console.error(`[stream-error] ${writeError.message}`);
        response.destroy(writeError);
      });
      return;
    }
    jsonResponse(response, status, { error: message });
  });
});

server.listen(port, "127.0.0.1", () => {
  console.log(`Libra chunk test UI: http://127.0.0.1:${port}`);
  console.log(`Libra-TTS endpoint: ${ttsUrl}`);
  console.log(`WAV output directory: ${outputDirectory}`);
});
