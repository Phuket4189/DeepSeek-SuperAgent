module github.com/Phuket4189/DeepSeek-SuperAgent/phuket/mesh

go 1.26.0

require (
	google.golang.org/grpc v1.83.2
	google.golang.org/protobuf v1.36.11
)

require superagent.local/demo v0.0.0 // indirect

require (
	github.com/Phuket4189/DeepSeek-SuperAgent/phuket v0.0.0
	golang.org/x/net v0.58.0 // indirect
	golang.org/x/sys v0.49.0 // indirect
	golang.org/x/text v0.41.0 // indirect
	google.golang.org/genproto/googleapis/rpc v0.0.0-20260526163538-3dc84a4a5aaa // indirect
)

replace github.com/Phuket4189/DeepSeek-SuperAgent/phuket => ..

replace superagent.local/demo => ../..
