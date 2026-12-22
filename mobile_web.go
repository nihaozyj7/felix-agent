package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// MobileWebStatus 手机局域网访问的当前状态:候选访问链接与提示。
type MobileWebStatus struct {
	// URLs 可用的访问链接(首选在前):一台机器常有多块网卡,
	// 首位是推荐的局域网地址,后面是备用地址(一条打不开就换下一条)。
	URLs []string `json:"urls"`
	// Warning 防火墙未放行时的提示;空串表示无需提示。
	Warning string `json:"warning"`
}

type mobileWebServer struct {
	mu       sync.Mutex
	server   *http.Server
	listener net.Listener
	token    string
	port     int
}

var mobileWeb = &mobileWebServer{}

// UpdateMobileWeb 开启/关闭手机局域网访问,返回当前状态(关闭时 URL 为空)。
// 每次「开启」都换一个新口令:关闭再打开即视为旧链接作废;关闭时把口令清掉。
// 服务没关过就重启程序,则沿用设置里存下的口令与端口,链接保持不变。
func (a *App) UpdateMobileWeb(enabled bool) (MobileWebStatus, error) {
	cfg := a.loadSettings()
	if !enabled {
		cfg.MobileWebEnabled = false
		cfg.MobileWebToken = ""
		if err := a.SaveConfig(cfg); err != nil {
			return MobileWebStatus{}, err
		}
		mobileWeb.stop()
		return MobileWebStatus{}, nil
	}
	var b [24]byte
	if _, err := rand.Read(b[:]); err != nil {
		return MobileWebStatus{}, err
	}
	cfg.MobileWebToken = hex.EncodeToString(b[:])
	cfg.MobileWebEnabled = true
	port, err := mobileWeb.start(a, cfg.MobileWebToken, cfg.MobileWebPort)
	if err != nil {
		return MobileWebStatus{}, err
	}
	cfg.MobileWebPort = port
	if err := a.SaveConfig(cfg); err != nil {
		mobileWeb.stop()
		return MobileWebStatus{}, err
	}
	ensureMobileWebFirewall()
	return mobileWebStatus(), nil
}

// GetMobileWebStatus 返回服务当前状态(设置弹窗打开时回显用;服务未开启时 URLs 为空)
func (a *App) GetMobileWebStatus() MobileWebStatus { return mobileWebStatus() }

// mobileWebStatus 拼出当前状态:候选链接 + 防火墙未放行时的提示
func mobileWebStatus() MobileWebStatus {
	st := MobileWebStatus{URLs: mobileWeb.currentURLs()}
	if len(st.URLs) > 0 && !firewallAllowed() {
		st.Warning = "防火墙未放行,手机可能连不上:请在 Windows 防火墙里允许 felix.exe 的入站连接(或以管理员身份运行 Felix 后再开启服务)"
	}
	return st
}

// ensureMobileWebFirewall 尝试放行防火墙入站:失败只记日志,服务本身照常监听
func ensureMobileWebFirewall() {
	if err := firewallEnsure(); err != nil {
		log.Printf("放行移动端 Web 防火墙入站失败: %v", err)
	}
}

// RetryMobileWebFirewall 再次尝试放行防火墙(不换口令、不重启服务),返回最新状态
func (a *App) RetryMobileWebFirewall() MobileWebStatus {
	ensureMobileWebFirewall()
	return mobileWebStatus()
}

// start 启动(或用同一口令复用)服务,返回实际监听端口。
// preferredPort > 0 时优先占用上次的端口,让重启后的链接不变;占用失败退回系统分配。
func (s *mobileWebServer) start(a *App, token string, preferredPort int) (int, error) {
	if token == "" {
		return 0, fmt.Errorf("移动端访问口令为空")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.server != nil && s.token == token {
		return s.port, nil
	}
	if s.server != nil {
		_ = s.server.Close()
		s.server = nil
		s.listener = nil
	}
	ln, err := listenMobile(preferredPort)
	if err != nil {
		return 0, err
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
			http.Error(w, "conversation history unavailable", http.StatusConflict)
			return
		}
		var history []ChatMsg
		if err := json.Unmarshal(snap.Messages, &history); err != nil {
			http.Error(w, "conversation history unavailable", http.StatusConflict)
			return
		}
		a.StartStream(StreamRequest{ConvId: q.ConvId, Prompt: strings.TrimSpace(q.Prompt), History: history, RequestId: fmt.Sprintf("mobile-%d", time.Now().UnixNano())})
		w.WriteHeader(http.StatusAccepted)
	})
	s.listener, s.server = ln, &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	srv := s.server
	safeGo("移动端 Web 服务", func() { _ = srv.Serve(ln) })
	return s.port, nil
}

// listenMobile 优先绑定上次的端口(重启后链接不变),不可用再退回系统分配
func listenMobile(preferred int) (net.Listener, error) {
	if preferred > 0 {
		if ln, err := net.Listen("tcp", fmt.Sprintf(":%d", preferred)); err == nil {
			return ln, nil
		}
	}
	return net.Listen("tcp", ":0")
}

// currentURLs 所有可用的访问链接,局域网地址优选的在前(未运行时为 nil)
func (s *mobileWebServer) currentURLs() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.listener == nil {
		return nil
	}
	ips := lanIPs()
	if len(ips) == 0 {
		ips = []string{"127.0.0.1"}
	}
	out := make([]string, 0, len(ips))
	for _, ip := range ips {
		out = append(out, fmt.Sprintf("http://%s:%d/?token=%s", ip, s.port, s.token))
	}
	return out
}

// lanCandidate 一个候选的本机 IPv4 地址及其网卡名
// (网卡名只用于分辨虚拟网卡,不参与展示)
type lanCandidate struct {
	ip   net.IP
	name string
}

// lanIPs 本机可能被局域网设备访问到的 IPv4 地址,越可能被访问到的越靠前。
func lanIPs() []string {
	cands := lanCandidates()
	ranked := rankLANIPs(cands, outboundIP())
	return ranked
}

// lanCandidates 枚举可用网卡上的 IPv4 地址(去掉回环、链路本地与虚拟隧道网的保留段)
func lanCandidates() []lanCandidate {
	ifs, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var out []lanCandidate
	for _, i := range ifs {
		if i.Flags&net.FlagUp == 0 || i.Flags&net.FlagLoopback != 0 {
			continue
		}
		as, err := i.Addrs()
		if err != nil {
			continue
		}
		for _, a := range as {
			ip, _, err := net.ParseCIDR(a.String())
			if err == nil && usableLANIP(ip) {
				out = append(out, lanCandidate{ip: ip.To4(), name: i.Name})
			}
		}
	}
	return out
}

// usableLANIP 该地址是否可能被同一局域网的另一台设备访问到
func usableLANIP(ip net.IP) bool {
	v4 := ip.To4()
	if v4 == nil || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsMulticast() || ip.IsUnspecified() {
		return false
	}
	// 198.18.0.0/15:代理 TUN 虚拟网卡(TUN 模式 VPN)常用的保留段,手机访问不到
	if v4[0] == 198 && (v4[1] == 18 || v4[1] == 19) {
		return false
	}
	// 100.64.0.0/10:运营商 NAT / 组网工具(Tailscale 等)常用段,不是家里的局域网
	if v4[0] == 100 && v4[1] >= 64 && v4[1] <= 127 {
		return false
	}
	return true
}

// virtualAdapterHints 虚拟网卡的常见命名,命中则排在物理网卡之后
var virtualAdapterHints = []string{
	"vethernet", "hyper-v", "wsl", "docker", "vmware", "virtualbox", "vbox",
	"tailscale", "zerotier", "clash", "mihomo", "meta", "tun", "tap", "wireguard",
	"loopback", "isatap", "teredo", "npcap", "bluetooth", "蓝牙",
}

// rankLANIPs 给候选地址排序,越可能被同一局域网的手机访问到的越靠前:
// 私有网段(RFC1918)优先,其次物理网卡优先于虚拟网卡,同分时默认路由出口地址优先。
func rankLANIPs(cands []lanCandidate, outbound string) []string {
	type scored struct {
		ip    string
		score int
	}
	var list []scored
	seen := map[string]bool{}
	for _, c := range cands {
		if !usableLANIP(c.ip) {
			continue
		}
		ip := c.ip.String()
		if seen[ip] {
			continue
		}
		seen[ip] = true
		score := 0
		if !isPrivateIPv4(c.ip) {
			score += 20
		}
		if looksVirtualAdapter(c.name) {
			score += 5
		}
		if ip != outbound {
			score++
		}
		list = append(list, scored{ip: ip, score: score})
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].score < list[j].score })
	out := make([]string, 0, len(list))
	for _, s := range list {
		out = append(out, s.ip)
	}
	return out
}

// isPrivateIPv4 是否 RFC1918 私有地址(家用局域网最常见的形态)
func isPrivateIPv4(ip net.IP) bool {
	v4 := ip.To4()
	if v4 == nil {
		return false
	}
	switch v4[0] {
	case 10:
		return true
	case 172:
		return v4[1] >= 16 && v4[1] <= 31
	case 192:
		return v4[1] == 168
	}
	return false
}

// looksVirtualAdapter 网卡名是否像虚拟网卡
func looksVirtualAdapter(name string) bool {
	n := strings.ToLower(name)
	for _, h := range virtualAdapterHints {
		if strings.Contains(n, h) {
			return true
		}
	}
	return false
}

// outboundIP 默认路由出口的源地址(仅作排序时的加分项,失败返回空串)
func outboundIP() string {
	conn, err := net.Dial("udp", "223.5.5.5:53")
	if err != nil {
		return ""
	}
	defer conn.Close()
	if a, ok := conn.LocalAddr().(*net.UDPAddr); ok {
		return a.IP.String()
	}
	return ""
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
