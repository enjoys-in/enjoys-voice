# Local Libra-TTS streaming check

Build and run the isolated CPU service from the repository root:

```powershell
docker compose -f docker/libra-tts-test/docker-compose.yml up --build -d
docker compose -f docker/libra-tts-test/docker-compose.yml logs -f
```

The first start downloads the Libra-TTS Q8_0 model into a named Docker volume.
The service is limited to 6 CPUs and 6 GiB RAM; Docker Desktop must be allowed
to use at least 6 CPUs. It listens only on `127.0.0.1:8090`.

After the container is healthy, measure incremental PCM events:

```powershell
.\docker\libra-tts-test\probe.ps1
```

The probe succeeds only if it receives multiple `speech.audio.delta` events and
the first audio event arrives before the HTTP response finishes. It also reports
first-audio latency and real-time factor (RTF); chunked output alone does not
guarantee that CPU inference can keep up with call playback. Audio is returned
as base64-encoded, 24 kHz mono PCM inside SSE events.

For a browser UI that plays chunks as they arrive and saves the completed
response as a WAV, start the dependency-free Node test server in another
terminal:

```powershell
node .\docker\libra-tts-test\node-test\server.mjs
```

Open `http://127.0.0.1:8091`, enter text, and click **Generate**. The page
buffers 1.5 seconds of PCM audio before starting playback, giving the model time
to send multiple chunks first. On a slow model this may add more than 1.5 seconds
of wall-clock latency. The buffer can smooth short bursts but cannot compensate
for sustained inference slower than playback. The Node
console and page log each audio chunk; the page reports playback gaps and
provides a download link when the WAV is saved under
`docker/libra-tts-test/node-test/output/`.

Stop the service without deleting the cached model:

```powershell
docker compose -f docker/libra-tts-test/docker-compose.yml down
```
