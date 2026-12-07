build:
	go build -o bin/acr-pull-secret-sync .

test:
	go test -race ./...

vet:
	go vet ./...

lint-chart:
	helm lint charts/acr-pull-secret-sync -f charts/acr-pull-secret-sync/ci-values.yaml

image:
	docker build -t acr-pull-secret-sync:dev .

.PHONY: build test vet lint-chart image

helm.create.releases:
	helm package charts/acr-pull-secret-sync --destination charts/releases
	helm repo index charts/releases

.PHONY: helm.create.releases
