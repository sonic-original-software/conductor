ARG build_dir=/go/src
ARG artifact_name=app
ARG module_path=.

FROM golang:alpine AS deps
ARG module_path=.
ARG build_dir
WORKDIR ${build_dir}
COPY ${module_path}/go.mod ${module_path}/go.sum ./
RUN go mod download


FROM deps AS build
ARG artifact_name
COPY . .
RUN CGO_ENABLED=0 go build -v -ldflags="-w -s" -o ${artifact_name} ${module_path}


FROM scratch AS run
ARG build_dir
ARG artifact_name

COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=build ${build_dir}/${artifact_name} /app

CMD ["/app"]
