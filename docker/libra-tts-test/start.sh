#!/bin/sh
set -eu

MODEL_PATH=/models/Libra-TTS-GGUF/libra-tts-q8_0.gguf

if [ ! -s "$MODEL_PATH" ]; then
    /src/build/libra/bin/audiocpp_model_manager install libra_tts_q8_0 --models-root /models
fi

if [ ! -s "$MODEL_PATH" ]; then
    echo "Libra-TTS model installation completed without the expected GGUF: $MODEL_PATH" >&2
    exit 1
fi

exec /src/build/libra/bin/audiocpp_server --config /app/server.json --no-ui --log
