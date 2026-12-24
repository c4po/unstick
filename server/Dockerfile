# Build from the server/ directory:  docker build -t approval-hub .
FROM node:26-slim
WORKDIR /app
COPY package.json ./
COPY src ./src
ENV NODE_ENV=production PORT=8080 HUB_DB=/data/hub.db
# Runs as root on purpose: platform volumes (Fly, Railway, ...) mount root-owned,
# and this container does one thing. Tighten if your platform lets you chown the volume.
VOLUME /data
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=3s CMD node -e "fetch('http://127.0.0.1:'+(process.env.PORT||8080)+'/healthz').then(r=>process.exit(r.ok?0:1)).catch(()=>process.exit(1))"
CMD ["node", "src/index.mjs"]
