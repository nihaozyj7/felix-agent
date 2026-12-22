package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type mobileWebServer struct {
	mu       sync.Mutex
	server   *http.Server
	listener net.Listener
	token    string
	port     int
}

var mobileWeb = &mobileWebServer{}

func (a *App) UpdateMobileWeb(enabled bool) (string, error) {
	cfg := a.loadSettings()
	if enabled && cfg.MobileWebToken == "" {
		var b [24]byte
		if _, err := rand.Read(b[:]); err != nil {
			return "", err
		}
		cfg.MobileWebToken = hex.EncodeToString(b[:])
	}
	cfg.MobileWebEnabled = enabled
	if err := a.SaveConfig(cfg); err != nil {
		return "", err
	}
	if !enabled {
		mobileWeb.stop()
		return "", nil
	}
	if err := mobileWeb.start(a, cfg.MobileWebToken); err != nil {
		return "", err
	}
	return mobileWeb.address() + "/?token=" + cfg.MobileWebToken, nil
}

func (s *mobileWebServer) start(a *App, token string) error {
	if token == "" {
		return fmt.Errorf("移动端访问口令为空")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.server != nil && s.token == token {
		return nil
	}
	if s.server != nil {
		_ = s.server.Close()
		s.server = nil
	}
	ln, err := net.Listen("tcp", ":0")
	if err != nil {
		return err
	}
	s.port, s.token = ln.Addr().(*net.TCPAddr).Port, token
	mux := http.NewServeMux()
	auth := func(r *http.Request) bool { return r.URL.Query().Get("token") == token }
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		if !auth(r) {
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = fmt.Fprint(w, mobilePage)
	})
	mux.HandleFunc("/api/conversations", func(w http.ResponseWriter, r *http.Request) {
		if !auth(r) {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		base, err := appDataDir()
		if err != nil {
			http.Error(w, "unavailable", 500)
			return
		}
		files, _ := os.ReadDir(filepath.Join(base, "conversations"))
		out := []ConvSnapshot{}
		for _, f := range files {
			if f.IsDir() || !strings.HasSuffix(f.Name(), ".json") || strings.HasSuffix(f.Name(), ".bak") {
				continue
			}
			snap := a.LoadConversation(strings.TrimSuffix(f.Name(), ".json"))
			if snap.ConvId != "" {
				out = append(out, snap)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(out)
	})
	mux.HandleFunc("/api/send", func(w http.ResponseWriter, r *http.Request) {
		if !auth(r) {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if r.Method != http.MethodPost {
			http.Error(w, "method", http.StatusMethodNotAllowed)
			return
		}
		if r.ContentLength > 64*1024 {
			http.Error(w, "request too large", http.StatusRequestEntityTooLarge)
			return
		}
		var q struct {
			ConvId string `json:"convId"`
			Prompt string `json:"prompt"`
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024)).Decode(&q) != nil || q.ConvId == "" || strings.TrimSpace(q.Prompt) == "" {
			http.Error(w, "bad request", 400)
			return
		}
		snap := a.LoadConversation(q.ConvId)
		if snap.ConvId == "" {
			http.Error(w, "conversation not found", 404)
			return
		}
		if !json.Valid(snap.Messages) {
			http.Error(w, "conversation history unavailable", 409)
			return
		}
		var history []ChatMsg
		if err := json.Unmarshal(snap.Messages, &history); err != nil {
			http.Error(w, "conversation history unavailable", 409)
			return
		}
		a.StartStream(StreamRequest{ConvId: q.ConvId, Prompt: strings.TrimSpace(q.Prompt), History: history, RequestId: fmt.Sprintf("mobile-%d", time.Now().UnixNano())})
		w.WriteHeader(http.StatusAccepted)
	})
	s.listener, s.server = ln, &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	srv := s.server
	safeGo("移动端 Web 服务", func() { _ = srv.Serve(ln) })
	return nil
}

func (s *mobileWebServer) address() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.listener == nil {
		return ""
	}
	return fmt.Sprintf("http://%s:%d", lanIP(), s.port)
}

func lanIP() string {
	ifs, _ := net.Interfaces()
	for _, i := range ifs {
		if i.Flags&net.FlagUp == 0 || i.Flags&net.FlagLoopback != 0 {
			continue
		}
		as, _ := i.Addrs()
		for _, a := range as {
			ip, _, err := net.ParseCIDR(a.String())
			if err == nil && ip.To4() != nil && !ip.IsLoopback() {
				return ip.String()
			}
		}
	}
	return "127.0.0.1"
}

func (s *mobileWebServer) stop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.server != nil {
		_ = s.server.Close()
		s.server = nil
		s.listener = nil
		s.token = ""
	}
}

const mobilePage = `<!doctype html><meta name="viewport" content="width=device-width,initial-scale=1"><meta charset="utf-8"><title>Felix 对话</title><style>body{font:16px system-ui;max-width:720px;margin:auto;padding:16px;background:#111827;color:#eee}select,textarea,button{box-sizing:border-box;font:inherit;padding:12px;border-radius:8px;width:100%;margin:8px 0}article{white-space:pre-wrap;overflow-wrap:anywhere;background:#1f2937;padding:12px;border-radius:12px;margin:8px 0}button{background:#2563eb;color:white;border:0}small{color:#aab}</style><h2>Felix · 对话</h2><select id="c" aria-label="选择对话"></select><main id="m"></main><textarea id="p" rows="3" placeholder="输入消息"></textarea><button id="send">发送</button><small id="status"></small><script>const t=new URLSearchParams(location.search).get('token'),$=s=>document.querySelector(s);let cs=[];async function refresh(){const r=await fetch('/api/conversations?token='+encodeURIComponent(t),{cache:'no-store'});if(!r.ok)throw Error('访问失败');cs=await r.json();const sel=$('#c'),id=sel.value;sel.replaceChildren(...cs.map(x=>new Option(x.title||x.convId,x.convId)));if(cs.some(x=>x.convId===id))sel.value=id;render()}function render(){const x=cs.find(x=>x.convId===$('#c').value);$('#m').replaceChildren();if(!x)return;let ms=[];try{ms=JSON.parse(x.messages||'[]')}catch{};ms.forEach(m=>{const a=document.createElement('article'),role=m.role||m.type||'消息',content=typeof m.content==='string'?m.content:(m.text||'');a.textContent=role+': '+content;$('#m').append(a)});window.scrollTo(0,document.body.scrollHeight)}async function send(){const prompt=$('#p').value.trim(),convId=$('#c').value;if(!prompt||!convId)return;$('#send').disabled=true;try{const r=await fetch('/api/send?token='+encodeURIComponent(t),{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({convId,prompt})});if(!r.ok)throw Error(await r.text());$('#p').value='';$('#status').textContent='已发送';setTimeout(refresh,900)}catch(e){$('#status').textContent=String(e)}finally{$('#send').disabled=false}}$('#send').onclick=send;$('#c').onchange=render;refresh().catch(e=>$('#status').textContent=String(e));setInterval(()=>refresh().catch(()=>{}),3000)</script>`
