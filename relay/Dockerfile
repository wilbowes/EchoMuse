# One static program, no shell, not root. docs/relay-security.md
FROM golang:1.27.5@sha256:69a66737734b5ce5a8fd0d5f4a6f2cfa052d4c5771d9617947b0603680551deb AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download && go mod verify
COPY *.go ./
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.version=$VERSION" -o /relay .

FROM scratch
COPY --from=build /relay /relay
USER 65534:65534
ENV PORT=8080
EXPOSE 8080
ENTRYPOINT ["/relay"]
