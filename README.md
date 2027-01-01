# Capsule

[![CI](https://github.com/Luppole/Capsule/actions/workflows/ci.yml/badge.svg)](https://github.com/Luppole/Capsule/actions/workflows/ci.yml)

A container runtime built from scratch in Go. It pulls real images from Docker Hub, runs them in isolation, connects them to a network, and builds new ones from a Dockerfile.

It doesn't use Docker, containerd or runc. The only Go dependency is `golang.org/x/sys`, for system call numbers and wrappers.

![A recorded terminal session: Capsule runs nginx with a memory limit, shows its processes and resource use, and builds and runs an image from a Dockerfile](docs/demo.webp)

## Try it

You need Linux 5.12 or newer on x86-64 or ARM64, and `iptables`. Download the program from the [latest release](https://github.com/Luppole/Capsule/releases/latest):

```sh
curl -L https://github.com/Luppole/Capsule/releases/latest/download/capsule-linux-amd64.tar.gz | tar xz capsule
sudo install capsule /usr/local/bin/

sudo capsule run -it alpine sh
```

On ARM64, take `capsule-linux-arm64.tar.gz`. To build it yourself, you need Go 1.26:

```sh
git clone https://github.com/Luppole/Capsule
cd Capsule
make build
sudo make install
```

## What it can do

| Area | Supported |
| --- | --- |
| Images | `pull`, `images`, `rmi`. Any public OCI or Docker registry, with every digest checked |
| Running | `run` in the foreground, with a terminal (`-it`) or in the background (`-d`), and `exec` |
| Managing | `ps`, `logs -f`, `start`, `stop`, `kill`, `rm`, `inspect`, live `stats` |
| Limits | `--memory`, `--cpus`, `--pids-limit`, on cgroup v1 and v2 |
| Files | Volumes (`-v`), `--tmpfs`, `--read-only` |
| Network | A private address for each container, internet access, published ports (`-p`) |
| Security | `--cap-add`, `--cap-drop`, `-u`, a seccomp filter that is always on |
| Building | Multi-stage Dockerfiles, `ARG`, `COPY --from`, `.dockerignore`, a layer cache |

The official nginx, Redis, PostgreSQL, Python, Node.js, Ubuntu and Debian images all run.

```dockerfile
FROM golang:1.26-alpine AS build
WORKDIR /src
COPY . .
RUN CGO_ENABLED=0 go build -o /app .

FROM scratch
COPY --from=build /app /app
ENTRYPOINT ["/app"]
```

```sh
sudo capsule build -t my-app .
sudo capsule run --rm --memory 64m my-app
```

## How it works

A container is an ordinary Linux process that the kernel shows a different view of the system. This is what happens during `capsule run alpine sh`:

```mermaid
flowchart LR
    subgraph host [Host]
        cli[capsule run] --> start[Copy itself into<br>new namespaces]
        start --> prepare[Set limits and<br>plug in the network]
    end
    subgraph container [Inside the namespaces]
        prepare --> root[Stack the layers and<br>pivot into them]
        root --> drop[Drop privileges and<br>filter system calls]
        drop --> exec[Become sh]
    end
```

- **Namespaces** hide the host's processes, mounts, network, hostname and IPC. Go can't run code between `fork` and `exec`, so Capsule starts a second copy of itself in the new namespaces. That copy sets the container up from inside, and then replaces itself with your program.
- **Overlayfs** stacks the image's read-only layers under one writable directory. Ten containers from the same image share its files, and deleting a container deletes one directory.
- **Control groups** enforce the limits. Capsule writes to the kernel's files directly.
- **Networking** uses a bridge and a virtual cable for each container, created by a small [netlink client](internal/netlink) instead of the `ip` program.
- **Privileges** go in layers: a short list of capabilities, a [seccomp filter](internal/sandbox/seccomp.go) written as raw BPF, and a flag that stops setuid programs from getting anything back.

### Design decisions

**There is no daemon.** Each container has one manager process: the `capsule run` command itself, or a background copy of it. A file lock shows whether that manager is alive, and the kernel releases the lock if it crashes. The same trick hands out IP addresses, so a crash can't leak one.

**Capsule runs from a sealed copy in memory.** A malicious container could otherwise reach the real program through `/proc` and overwrite it, which is how [CVE-2019-5736](https://nvd.nist.gov/vuln/detail/CVE-2019-5736) broke out of runc.

**The build cache has no index.** Each layer is named after a hash of everything that led to it: the parent layer, the command, and the content of the copied files. If a layer with that name exists, the step is already done.

## Find your way around

| Package | Job |
| --- | --- |
| [`sandbox`](internal/sandbox) | Namespaces, mounts, capabilities, seccomp and the final `exec` |
| [`engine`](internal/engine) | Creating, managing and stopping containers |
| [`cgroup`](internal/cgroup) | Limits and usage |
| [`network`](internal/network), [`netlink`](internal/netlink) | Bridge, addresses, NAT and published ports |
| [`registry`](internal/registry), [`layer`](internal/layer), [`image`](internal/image) | Downloading, unpacking and storing images |
| [`build`](internal/build) | Dockerfile parser, `COPY` and the cache |

## Limits

Capsule is for learning, so don't use it to run code that you don't trust. It has no user namespaces, which means that root in a container is also root on the host, held back only by the protections above. It also has no `push`, no image layers compressed with zstd, no UDP ports, no IPv6, and no lookup of other containers by name.

## Test it

```sh
make test         # unit tests
make integration  # real containers, needs root
make lint
```

GitHub Actions runs both suites on cgroup v2. They include checks that a container can't mount filesystems, create devices or start new namespaces.

## License

[MIT](LICENSE)
