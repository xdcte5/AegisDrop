FROM node:26-alpine AS frontend
WORKDIR /src
COPY frontend/package.json frontend/package-lock.json ./
RUN npm ci
COPY frontend .
RUN npm run typecheck && npm run build

FROM golang:1.27-alpine AS backend
WORKDIR /src
COPY backend/go.mod backend/go.sum ./
RUN go mod download
COPY backend .
RUN CGO_ENABLED=0 go build -trimpath -ldflags=-s -o /server .

FROM gcr.io/distroless/static:nonroot
WORKDIR /app
COPY --from=backend /server .
COPY --from=frontend /src/dist static
EXPOSE 8080
ENTRYPOINT ["/app/server"]
