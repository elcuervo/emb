# Stage 1: build the Go binary with ONNX Runtime
FROM golang:1.26-bookworm AS builder

ARG TARGETARCH
# Runtime versions come from .github/versions.env. A non-empty build arg is
# checked against that file, so a caller cannot silently build a different
# version than the repository declares.
ARG ORT_VERSION=""
ARG TOKENIZERS_VERSION=""
# Build version injected into the binary (reported by INFO / -version).
# Defaults to the repo VERSION file, so the image never silently reports "dev"
# when git tags are unavailable in the build context. Override per build, e.g.
# --build-arg EMB_VERSION=v0.2.5 (CI/releases).
ARG EMB_VERSION=""

COPY .github/versions.env /tmp/versions.env

# Install ONNX Runtime from the official NuGet package: the GitHub release
# archive this used to fetch is no longer published. Headers are under
# build/native/include and the shared library under runtimes/<rid>/native.
RUN set -eux; \
    arg_ort="${ORT_VERSION}"; \
    . /tmp/versions.env; \
    if [ -n "${arg_ort}" ] && [ "${arg_ort#v}" != "${ORT_VERSION#v}" ]; then \
      echo "error: ORT_VERSION ${arg_ort} does not match .github/versions.env ${ORT_VERSION}" >&2; \
      exit 1; \
    fi; \
    case ${TARGETARCH} in \
      amd64) ORT_RID=linux-x64 ;; \
      arm64) ORT_RID=linux-arm64 ;; \
      *) echo "unsupported arch: ${TARGETARCH}"; exit 1 ;; \
    esac; \
    curl -fsSL "https://api.nuget.org/v3-flatcontainer/microsoft.ml.onnxruntime/${ORT_VERSION}/microsoft.ml.onnxruntime.${ORT_VERSION}.nupkg" \
      -o /tmp/onnx.zip; \
    python3 -m zipfile -e /tmp/onnx.zip /tmp/onnx; \
    mkdir -p /opt/onnxruntime/include /opt/onnxruntime/lib; \
    cp /tmp/onnx/build/native/include/*.h /opt/onnxruntime/include/; \
    cp /tmp/onnx/runtimes/${ORT_RID}/native/libonnxruntime*.so /opt/onnxruntime/lib/; \
    rm -rf /tmp/onnx /tmp/onnx.zip; \
    ls /opt/onnxruntime/lib/

# Install libtokenizers pre-built static library (same arch mapping as ONNX)
RUN set -eux; \
    arg_tok="${TOKENIZERS_VERSION}"; \
    . /tmp/versions.env; \
    if [ -n "${arg_tok}" ] && [ "${arg_tok#v}" != "${TOKENIZERS_VERSION#v}" ]; then \
      echo "error: TOKENIZERS_VERSION ${arg_tok} does not match .github/versions.env ${TOKENIZERS_VERSION}" >&2; \
      exit 1; \
    fi; \
    case ${TARGETARCH} in \
      amd64) LT_ARCH=linux-x86_64 ;; \
      arm64) LT_ARCH=linux-aarch64 ;; \
    esac; \
    curl -fsSL "https://github.com/daulet/tokenizers/releases/download/${TOKENIZERS_VERSION}/libtokenizers.${LT_ARCH}.tar.gz" \
      -o /tmp/libtokenizers.tgz; \
    mkdir -p /opt/libtokenizers; \
    tar xzf /tmp/libtokenizers.tgz -C /opt/libtokenizers; \
    rm /tmp/libtokenizers.tgz

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .

RUN set -eux; \
    case ${TARGETARCH} in \
      amd64) ORT_ARCH=x64 ;; \
      arm64) ORT_ARCH=aarch64 ;; \
    esac; \
    ORT_DIR=/opt/onnxruntime; \
    EMB_VER="${EMB_VERSION:-$(cat /src/VERSION 2>/dev/null || echo dev)}"; \
    CGO_ENABLED=1 \
    CGO_CFLAGS="-I${ORT_DIR}/include" \
    CGO_LDFLAGS="-L${ORT_DIR}/lib -lonnxruntime -L/opt/libtokenizers -Wl,-rpath,\$ORIGIN" \
    go build -ldflags="-X main.version=${EMB_VER}" -o /emb ./cmd/emb && \
    CGO_ENABLED=0 go build -ldflags="-X main.version=${EMB_VER}" -o /emb-top ./cmd/emb-top && \
    CGO_ENABLED=0 go build -ldflags="-X main.version=${EMB_VER}" -o /emb-stress ./cmd/emb-stress

# Copy ONNX libs to a version-independent path for the runtime stage
RUN set -eux; \
    rm -rf /opt/onnx-libs; \
    cp -a /opt/onnxruntime/lib /opt/onnx-libs

# Stage 2: minimal runtime image
FROM debian:bookworm-slim

ARG TARGETARCH

RUN apt-get update && apt-get install -y --no-install-recommends \
    ca-certificates \
    && rm -rf /var/lib/apt/lists/*

COPY --from=builder /opt/onnx-libs/libonnxruntime.so* /usr/lib/
COPY --from=builder /emb /usr/local/bin/emb
COPY --from=builder /emb-top /usr/local/bin/emb-top
COPY --from=builder /emb-stress /usr/local/bin/emb-stress

RUN ldconfig

RUN mkdir -p /etc/emb && echo 'listen: ":6379"\nmodels: {}' > /etc/emb/config.yaml

EXPOSE 6379
ENTRYPOINT ["emb", "-config", "/etc/emb/config.yaml"]
