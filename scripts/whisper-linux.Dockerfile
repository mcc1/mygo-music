FROM ubuntu:22.04

RUN apt-get update && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends \
    build-essential cmake ninja-build libvulkan-dev python3 curl ca-certificates xz-utils

# Jammy supplies the runtime loader; the pinned SDK packages supply newer build-only headers and glslc.
# They come from LunarG's Ubuntu archive: its download page drops old SDK archives.
RUN set -eu; \
    fetch() { \
        curl -fsSL --retry 3 --connect-timeout 20 --max-time 300 \
            "https://packages.lunarg.com/vulkan/1.3.296/pool/main/$2" -o /tmp/vulkan.deb; \
        echo "$1  /tmp/vulkan.deb" | sha256sum -c -; \
        dpkg-deb -x /tmp/vulkan.deb /opt/vulkan; \
        rm /tmp/vulkan.deb; \
    }; \
    mkdir -p /opt/vulkan; \
    fetch 8d2a032c1849c9630bfcdacf09dd2c0a680730da4a45a0ded52819a8fa10b294 \
        s/shaderc/shaderc_2024.3~rc1-1lunarg22.04-1_amd64.deb; \
    fetch 4dc8835ed04f022694b28ea029be44f798741df8a2e681b584e7a1faa5a328ad \
        v/vulkan-headers/vulkan-headers_1.3.296.0~rc1-1lunarg22.04-1_all.deb

ENV VULKAN_SDK=/opt/vulkan/usr
WORKDIR /src
