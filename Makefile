ARCH        := $(patsubst aarch64,arm64,$(patsubst x86_64,amd64,$(shell uname -m)))

K8S_VERSION ?= 1.37.0
K8S_DIR     ?= $(HOME)/.cache/ffkube-k8s
ASSETS      := $(K8S_DIR)/k8s/$(K8S_VERSION)-linux-$(ARCH)

FFMPEG_IMAGE := $(shell sed -n 's/^FROM \(.*static-ffmpeg.*\) AS ffmpeg$$/\1/p' Dockerfile)
FFMPEG_DIR   := $(K8S_DIR)/$(subst :,-,$(notdir $(firstword $(subst @, ,$(FFMPEG_IMAGE)))))

HELM_VERSION ?= 4.3.3
HELM         := $(K8S_DIR)/helm-$(HELM_VERSION)/helm

.PHONY: build images generate test test-race test-tools print-assets print-ffmpeg print-helm ffmpeg ffmpeg-sources
build:
	go build -o bin/ ./cmd/...

generate:
	go tool controller-gen object paths=./api/...
	go tool controller-gen crd paths=./api/... output:crd:dir=config/crd
	cp config/crd/ffkube.io_*.yaml charts/ffkube/files/crds/
	mkdir -p charts/ffkube/files/dashboard && cp config/dashboard/ffkube.json charts/ffkube/files/dashboard/

# Real Kubernetes programs for the cluster test, without Docker.
test-tools: $(ASSETS)/kube-scheduler $(ASSETS)/kube-controller-manager $(HELM)
$(ASSETS)/kube-apiserver:
	go run sigs.k8s.io/controller-runtime/tools/setup-envtest@v0.25.3 use $(K8S_VERSION) --bin-dir $(K8S_DIR)
$(ASSETS)/kube-%: | $(ASSETS)/kube-apiserver
	chmod u+w $(ASSETS)
	curl -sfL -o $@.tmp https://dl.k8s.io/release/v$(K8S_VERSION)/bin/linux/$(ARCH)/$(@F)
	echo "$$(curl -sfL https://dl.k8s.io/release/v$(K8S_VERSION)/bin/linux/$(ARCH)/$(@F).sha256)  $@.tmp" | sha256sum -c
	chmod +x $@.tmp && mv $@.tmp $@

$(HELM):
	mkdir -p $(@D)
	curl -sfL -o $@.tar.gz https://get.helm.sh/helm-v$(HELM_VERSION)-linux-$(ARCH).tar.gz
	echo "$$(curl -sfL https://get.helm.sh/helm-v$(HELM_VERSION)-linux-$(ARCH).tar.gz.sha256sum | cut -d' ' -f1)  $@.tar.gz" | sha256sum -c
	tar xzf $@.tar.gz -C $(@D) --strip-components=1 linux-$(ARCH)/helm
	rm $@.tar.gz
	touch $@

print-helm:
	@echo $(HELM)

# The same ffmpeg as in the converter image, without Docker.
ffmpeg: $(FFMPEG_DIR)/ffmpeg
$(FFMPEG_DIR)/ffmpeg:
	mkdir -p $(FFMPEG_DIR)
	GOFLAGS= go run github.com/google/go-containerregistry/cmd/crane@v0.22.1 export --platform linux/$(ARCH) $(FFMPEG_IMAGE) $(FFMPEG_DIR)/image.tar
	tar xf $(FFMPEG_DIR)/image.tar -C $(FFMPEG_DIR) ffprobe ffmpeg
	rm $(FFMPEG_DIR)/image.tar
	touch $@

print-ffmpeg:
	@echo $(FFMPEG_DIR)

# All source code of the ffmpeg in the converter image, for a release. Needs Docker.
SOURCES_DIR ?= .cache/sources
ffmpeg-sources:
	python3 hack/ffmpeg-sources.py $(SOURCES_DIR)

images:
	docker build --target operator -t ffkube/operator:dev .
	docker build --target converter -t ffkube/converter:dev .

print-assets:
	@echo $(ASSETS)

# Tests write to $TMPDIR.
test: test-tools ffmpeg
	go vet ./...
	PATH=$(FFMPEG_DIR):$$PATH KUBEBUILDER_ASSETS=$(ASSETS) HELM=$(HELM) go test -parallel 4 ./...

# As in CI. Finds two goroutines that use the same data without protection. Needs a C
# compiler and more time; one package after the other, because it also needs memory.
test-race: test-tools ffmpeg
	PATH=$(FFMPEG_DIR):$$PATH KUBEBUILDER_ASSETS=$(ASSETS) HELM=$(HELM) go test -race -p 1 -parallel 2 -timeout 30m ./...
