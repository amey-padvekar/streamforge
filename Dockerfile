# The streaming server. The agent needs a desktop, so it runs outside containers.
FROM golang:1.25 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/server cmd/server
COPY internal internal
RUN CGO_ENABLED=0 go build -o /server ./cmd/server

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /server /server
# Listens on all addresses inside the container. Set API_KEY when you publish the port.
ENV SERVER_ADDR=:8080
EXPOSE 8080
ENTRYPOINT ["/server"]
