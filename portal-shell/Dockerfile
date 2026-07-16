FROM node:22.17.1-alpine AS build
WORKDIR /src
ARG PORTAL
COPY ${PORTAL}/package.json ${PORTAL}/package-lock.json ./
RUN npm ci
COPY ${PORTAL} ./app
COPY portal-shell ./portal-shell
RUN npm run build --prefix /src/app

FROM nginx:1.28.0-alpine
COPY portal-shell/nginx.conf /etc/nginx/nginx.conf
COPY --from=build /src/app/dist /usr/share/nginx/html
USER nginx
EXPOSE 8080
HEALTHCHECK --interval=15s --timeout=3s --retries=3 CMD wget -q -O /dev/null http://127.0.0.1:8080/healthz || exit 1
