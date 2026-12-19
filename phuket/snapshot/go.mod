module github.com/Phuket4189/DeepSeek-SuperAgent/phuket/snapshot

go 1.26.0

require (
	github.com/Phuket4189/DeepSeek-SuperAgent/phuket v0.0.0
	golang.org/x/text v0.41.0
)

require golang.org/x/sys v0.49.0 // indirect

require (
	github.com/gofrs/flock v0.13.2
	superagent.local/demo v0.0.0 // indirect
)

replace github.com/Phuket4189/DeepSeek-SuperAgent/phuket => ..

replace superagent.local/demo => ../..
