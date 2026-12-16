FROM debian:bookworm-slim
RUN apt-get update && apt-get install -y --no-install-recommends build-essential ca-certificates curl libpcre2-dev libssl-dev zlib1g-dev libavcodec-dev libavformat-dev libavfilter-dev libswscale-dev libxml2-dev && rm -rf /var/lib/apt/lists/*
WORKDIR /src
ADD nginx-vod-module.tar /src/nginx-vod-module/
RUN sed -i 's/\r$//' /src/nginx-vod-module/config && curl -fsSL https://nginx.org/download/nginx-1.26.3.tar.gz -o nginx.tar.gz && tar xzf nginx.tar.gz && cd nginx-1.26.3 && ./configure --prefix=/opt/nginx --with-http_ssl_module --with-threads --with-file-aio --add-module=/src/nginx-vod-module && make -j2 && make install
COPY nginx.conf /opt/nginx/conf/nginx.conf
EXPOSE 8080
ENTRYPOINT ["/opt/nginx/sbin/nginx", "-g", "daemon off;"]
