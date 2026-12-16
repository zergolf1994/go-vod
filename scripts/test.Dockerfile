FROM golang:1.25.5-bookworm
RUN apt-get update && apt-get install -y --no-install-recommends ffmpeg && rm -rf /var/lib/apt/lists/*
WORKDIR /workspace
CMD ["go", "test", "-race", "./..."]
