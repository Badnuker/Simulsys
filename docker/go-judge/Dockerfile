# Official Tier 1 sandbox sidecar image for Simulsys Docker Compose deployments.
# Bundles criyle/go-judge with the ICPC concise toolchain (gcc, g++, python3)
# and enforces -no-fallback so cgroup v2 isolation never silently degrades.
FROM criyle/go-judge:v1.14.2@sha256:f364e32903a4ed8fb8cfb7cc365a8513ac5e7edafa864c34eff94e0ff9e26874

RUN apt-get update && apt-get install -y --no-install-recommends \
    gcc \
    g++ \
    libc6-dev \
    python3 \
    procps \
    curl \
    && rm -rf /var/lib/apt/lists/*

WORKDIR /opt
EXPOSE 5050 5051

ENTRYPOINT ["/bin/sh", "-c", "mount -o remount,rw /sys/fs/cgroup && exec /opt/go-judge -enable-grpc -grpc-addr 0.0.0.0:5051 -http-addr 0.0.0.0:5050 -no-fallback \"$@\"", "--"]
