package workflows

import "cue.dev/x/githubactions"

githubactions.#Workflow & {
	name: "pipeline"
	on: {
		push: branches: ["main"]
		pull_request:      {}
		workflow_dispatch: {}
	}
	jobs: pipeline: {
		"runs-on": "ubuntu-latest"
		steps: [
			{uses: "actions/checkout@v7"},
			{
				uses: "actions/setup-go@v7"
				with: "go-version-file": "go.mod"
			},
			{
				name: "Cache CUE modules"
				uses: "actions/cache@v5"
				with: {
					path: "~/.cache/cue"
					key:  "cue-${{ hashFiles('cue.mod/module.cue') }}"
				}
			},
			{
				name: "Format"
				run:  "test -z \"$(gofmt -l .)\""
			},
			{
				name: "Lint"
				uses: "golangci/golangci-lint-action@v9"
			},
			{
				name: "Build"
				run:  "go build -o cuebernetes main.go"
			},
			{
				name: "Test"
				run:  "go test -v ./..."
			},
			{
				name: "Check workflows are up to date"
				uses: "sondr3/execuetion@v0.1.0"
				env: GITHUB_TOKEN: "${{ github.token }}"
			},
		]
	}
}
