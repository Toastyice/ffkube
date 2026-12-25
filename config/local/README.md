# Trial on Docker Desktop

Runs the operator on one local node. It uses local disk instead of the NFS
share and creates two short test videos by itself. It does not test NFS or
several workers.

## Before you start

- In Docker Desktop, turn on Kubernetes. The types "kubeadm" and "kind" both
  work. If a pod of a "kind" cluster cannot find the image you built, use
  "kubeadm".
- Give Docker at least 6 GB of memory and 30 GB of free disk space.

## Start

Run these in the main folder of the repository:

```sh
kubectl config use-context docker-desktop
docker build --target operator -t ffkube/operator:dev .
docker build --target converter -t ffkube/converter:dev .
kubectl apply -k config/local
kubectl -n ffkube rollout status deployment --timeout=5m
kubectl apply -k config/local/libraries
```

The last command must come second, because the cluster has to know the new
types first.

## Watch

```sh
kubectl -n ffkube get transcodes -w
kubectl -n ffkube exec deploy/files -- find . -type f
```

About a minute after the start, `anime` runs and `gameplay` waits, because
there is only one node. With several nodes it waits too, because the local disk
exists on only one of them; `get transcodes -o wide` shows the reason. The test videos take a few minutes. After that:

- `anime/out` and `gameplay/out` hold the H.265 files,
- `anime/.trash` and `gameplay/.trash` hold the originals.

Look at the result:

```sh
kubectl -n ffkube exec deploy/files -- sh -c 'ffprobe -v error -show_entries stream=codec_name,pix_fmt,width,height:stream_tags=language -of compact anime/out/*/*.mkv'
```

Expect `hevc`, `yuv420p10le`, only Japanese sound and only English subtitles.

## Use your own files

Copy a file in, and the result out. Use copies.

```sh
POD=$(kubectl -n ffkube get pod -l app.kubernetes.io/name=files -o name | cut -d/ -f2)
kubectl -n ffkube cp episode.mkv $POD:/media/anime/in/episode.mkv
kubectl -n ffkube cp $POD:/media/anime/out/episode.mkv result.mkv
```

In PowerShell, write `$POD = (kubectl -n ffkube get pod -l app.kubernetes.io/name=files -o name).Split("/")[1]`
and `${POD}:/media/...`.

## Remove

This also deletes the videos in the volume. The order matters: the operator
must still run while its queue is removed.

```sh
kubectl delete -k config/local/libraries
kubectl -n ffkube get transcodes      # repeat until it is empty
kubectl delete -k config/local
```
