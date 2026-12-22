# The self-test's machine: a screen, hands, a browser and SSH. 1loop itself
# is not in it, nor anything 1loop should do without (ripgrep).
FROM debian:trixie-slim
RUN apt-get update -q && apt-get install -y -q --no-install-recommends \
      xvfb openbox xdotool xclip x11-xkb-utils imagemagick python3 python3-pil openssh-client sshpass \
      chromium git procps fonts-dejavu-core libgl1 libegl1 libgl1-mesa-dri libx11-6 libxcursor1 libxrandr2 \
      libxinerama1 libxi6 libxxf86vm1 libxkbcommon0 libwayland-client0 libwayland-cursor0 libwayland-egl1 ca-certificates \
  && rm -rf /var/lib/apt/lists/* \
  && echo 'export CHROMIUM_FLAGS="$CHROMIUM_FLAGS --no-sandbox"' > /etc/chromium.d/container
