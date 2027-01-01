# The streaming server. The agent needs a desktop, so it runs outside containers.
FROM node:22 AS page
WORKDIR /page
COPY web/viewer/package.json web/viewer/package-lock.json ./
RUN npm ci
COPY web/viewer .
RUN npm run build

FROM golang:1.25 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/server cmd/server
COPY internal internal
RUN CGO_ENABLED=0 go build -o /server ./cmd/server

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /server /server
COPY --from=page /page/dist /viewer
ENV VIEWER_DIR=/viewer
# Listens on all addresses inside the container. Set API_KEY when you publish the port.
ENV SERVER_ADDR=:8080
EXPOSE 8080
ENTRYPOINT ["/server"]
