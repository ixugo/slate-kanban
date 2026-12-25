package desktop

import (
	"net"
	"net/http"
	"sync"
	"time"
	"uuid"
)

func serveDispatchTools(handler http.Handler) (string, func(), error) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return "", nil, err
	}
	path := "/" + uuid.NewV4().String()
	server := &http.Server{ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 15 * time.Second, IdleTimeout: 15 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != path || r.Header.Get("Origin") != "" || r.Method != "POST" {
			http.NotFound(w, r)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 256<<10)
		handler.ServeHTTP(w, r)
	})}
	go server.Serve(listener)
	return "http://" + listener.Addr().String() + path, sync.OnceFunc(func() { _ = server.Close() }), nil
}

// Pi does not provide the same HTTP MCP switch as Codex/Claude. Expose only
// the assigned tools through its per-run extension API, without enabling shell/write.
const piDispatchTool = `export default function(pi) {
 const resultSchema=%s
 const schemas={
 defer_review:{reason:{type:"string"},resume:{enum:["development","review"]},existing_ids:{type:"array",items:{type:"integer"}},create:{type:"array",items:{type:"object",properties:{title:{type:"string"},description:{type:"string"}},required:["title","description"]}}},

 get_guard_evidence:{comment_id:{type:"integer"},offset:{type:"integer"}},
 search_cards:{keywords:{type:"array",items:{type:"string"}}},
 update_card:{tags:{type:"array",items:{type:"string"}},waits_on:{type:"array",items:{type:"integer"}}}}
 for(const name of %s) pi.registerTool({
  name, label:"Slate", description:"Slate "+name,
  parameters:name==="submit_result"?resultSchema:{type:"object",properties:schemas[name],required:name==="defer_review"?["reason","resume"]:name==="update_card"?[]:name==="get_guard_evidence"?["comment_id"]:Object.keys(schemas[name]),additionalProperties:false},
  async execute(_id,args,signal) {
   const response=await fetch(%q,{method:"POST",signal,headers:{"Content-Type":"application/json","Accept":"application/json, text/event-stream"},
    body:JSON.stringify({jsonrpc:"2.0",id:1,method:"tools/call",params:{name,arguments:args}})})
   const data=await response.json()
   if (!response.ok||data.error||data.result?.isError) throw new Error(data.result?.content?.map(c=>c.text||"").join("\n")||data.error?.message||"Slate action rejected")
   return {content:data.result.content,details:{}}
  }
 })
}`
