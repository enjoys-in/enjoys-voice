FROM debian:trixie-slim

ARG AUDIOCPP_REF=6f2aa494b0a129401d0b853b51b318d697c8e9b3

ENV DEBIAN_FRONTEND=noninteractive
WORKDIR /src

RUN apt-get update \
 && apt-get install -y --no-install-recommends \
      build-essential \
      ca-certificates \
      cmake \
      curl \
      git \
      libcurl4-openssl-dev \
      libssl-dev \
      ninja-build \
      pkg-config \
 && rm -rf /var/lib/apt/lists/*

RUN git init /src \
 && git -C /src remote add origin https://github.com/0xShug0/audio.cpp.git \
 && git -C /src fetch --depth 1 origin "${AUDIOCPP_REF}" \
 && git -C /src checkout --detach FETCH_HEAD \
 && git -C /src submodule update --init --depth 1

RUN cmake -S /src -B /src/build/libra -G Ninja \
      -DCMAKE_BUILD_TYPE=Release \
      -DAUDIOCPP_MODEL_SET=custom \
      -DAUDIOCPP_MODELS=libra_tts \
      -DAUDIOCPP_DEPLOYMENT_BUILD=ON \
      -DAUDIOCPP_BUILD_NATIVE_MODEL_MANAGER=ON \
      -DAUDIOCPP_USE_SYSTEM_OPENSSL=ON \
      -DENGINE_ENABLE_CUDA=OFF \
      -DENGINE_ENABLE_VULKAN=OFF \
      -DENGINE_BUILD_TESTS=OFF \
      -DENGINE_BUILD_MODEL_TESTS=OFF \
 && cmake --build /src/build/libra --parallel 4 \
      --target audiocpp_server audiocpp_model_manager

COPY server.json /app/server.json
COPY start.sh /usr/local/bin/start-libra-tts
RUN chmod +x /usr/local/bin/start-libra-tts \
 && mkdir -p /models

EXPOSE 8080
VOLUME ["/models"]
ENTRYPOINT ["/usr/local/bin/start-libra-tts"]
