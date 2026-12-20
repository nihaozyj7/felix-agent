const $ = id => document.getElementById(id)
const files = [
 ['春季发布会复盘.md','8 KB','报名 1,280 人，实际到场 960 人。\n\n下一步\n提前两天发送提醒，并为候补观众预留席位。'],
 ['累计报名.svg','4 KB'],['每日新增.svg','3 KB'],
 ['报名概览.html','24 KB','报名转化看板'],
 ['各地区合作伙伴及媒体邀请渠道报名与签到明细最终核对版本.csv','86 KB','渠道,人数\n合作伙伴,720\n媒体,560','已更新'],
 ['活动站点','目录','├ index.html\n├ assets/\n└ README.md'],
 ['主持稿.pdf','230 KB','','文件不存在'],
 ['现场安排.txt','2 KB','09:00 签到\n10:00 开场'],['发布会资料.zip','8 MB','压缩包 · 仅展示信息'],
 ['活动需求.txt','1 KB','请整理报名数据和趋势图。']
]
const missing = i => files[i][3] === '文件不存在'
function preview(i){
 if(i===1 || i===2){
  const values = i===1?[12,20,33,46,55,72,84]:[40,26,55,60,38,72,50]
  return `<svg viewBox="0 0 300 128" role="img" aria-label="${files[i][0]}"><text x="16" y="22">${i===1?'累计报名   1,280':'每日新增   /   最近一周'}</text><path d="M15 52H285M15 82H285M15 112H285" stroke="var(--border)"/>${i===1?`<polyline fill="none" stroke="var(--link)" stroke-width="3" points="${values.map((v,k)=>`${18+k*44},${112-v}`).join(' ')}"/>`:values.map((v,k)=>`<rect fill="var(--success)" x="${22+k*38}" y="${112-v}" width="23" height="${v}"/>`).join('')}</svg>`
 }
 return `<div class="sheet"><strong>${i===3?'报名转化看板':files[i][0]}</strong><p>${i===3?'1,280 人报名　→　960 人到场':files[i][2]||files[i][3]}</p>${i===3?'<progress value="75" max="100"></progress> 75%':''}</div>`
}
function card(i,compact=false){
 const [name,size,,state]=files[i], ext=size==='目录'?'DIR':name.split('.').pop().toUpperCase()
 const color=({CSV:'success',PDF:'error',DIR:'warning',HTML:'warning'})[ext]||'link'
 const cover=!compact && ((i===1||i===2)||document.body.dataset.mode==='2' && [0,3,4].includes(i))
 return `<div class="file" data-index="${i}"><button class="open" title="${name}" ${missing(i)?'disabled':''}>${cover?preview(i):''}<span class="line"><b style="color:var(--${color})">${ext}</b><span class="info"><span>${name}</span><small>${size} <em>${state||''}</em></small></span></span></button>${missing(i)?'':'<button class="add" title="引用到输入框">＋</button>'}<button class="more" title="更多操作">···</button></div>`
}
let expanded=false
function render(){
 $('report').innerHTML=card(0)
 $('charts').innerHTML=card(1)+card(2)
 $('items').innerHTML=[3,4,5,6,7,8].slice(0,expanded?6:4).map(i=>card(i)).join('')
 $('expand').textContent=expanded?'收起 ↑':'展开其余 2 项 ↓'
}
document.querySelectorAll('nav button').forEach((b,i)=>b.onclick=()=>{document.body.dataset.mode=i;render()})
$('expand').onclick=()=>{expanded=!expanded;render()}
$('theme').onclick=()=>{
 const root=document.documentElement, light=root.dataset.theme==='light'
 root.dataset.theme=light?'dark':'light'; $('theme').textContent=light?'切到浅色':'切到深色'
}
const panel=document.querySelector('aside'), menu=$('menu'), refs=new Set()
function library(group=false){
 panel.hidden=false
 $('content').innerHTML=`<h3>${group?'发布会归档':'对话文件'}</h3><input placeholder="搜索文件名"><div id="results"></div>`
 const search=$('content').querySelector('input')
 search.oninput=()=>{
  $('results').innerHTML=files.map(([name],i)=>(!group||i>=3&&i<=8)&&name.toLowerCase().includes(search.value.toLowerCase())?card(i,true):'').join('')||'没有匹配的文件'
 }; search.oninput();search.focus()
}
$('library').onclick=$('back').onclick=()=>library()
$('all').onclick=()=>library(true)
$('closePanel').onclick=()=>panel.hidden=true
function openFile(i){
 panel.hidden=false
 $('content').innerHTML=`<h3>${files[i][0]}</h3>${preview(i)}<button>＋ 引用到输入框</button>`
 $('content').querySelector('button').onclick=()=>add(i)
}
function add(i){
 refs.add(i);panel.hidden=true
 $('refs').innerHTML=Array.from(refs,k=>`<button data-remove="${k}">${files[k][0]} ×</button>`).join('')
 document.querySelector('footer input').focus()
}
$('refs').onclick=e=>{if(e.target.matches('button')){refs.delete(+e.target.dataset.remove);e.target.remove()}}
function actions(e){
 const row=e.target.closest('.file');if(!row)return
 const i=+row.dataset.index
 if(e.type==='contextmenu'||e.target.closest('.more')){
  e.preventDefault();menu.innerHTML=`${missing(i)?'':'<button>预览</button><button>引用到输入框</button>'}<button>复制文件名</button>`
  menu.showPopover();const r=row.getBoundingClientRect()
  menu.style.left=Math.min(e.clientX||r.left,innerWidth-menu.offsetWidth)+'px'
  menu.style.top=Math.min(e.clientY||r.top,innerHeight-menu.offsetHeight)+'px'
  menu.onclick=async ev=>{
   if(!ev.target.matches('button'))return
   const action=ev.target.textContent;menu.hidePopover()
   if(action==='预览')openFile(i)
   else if(action==='引用到输入框')add(i)
   else try{await navigator.clipboard.writeText(files[i][0])}catch{prompt('请手动复制',files[i][0])}
  }
 }else if(e.target.closest('.add'))add(i)
 else if(!missing(i))openFile(i)
}
document.addEventListener('click',actions);document.addEventListener('contextmenu',actions)
document.addEventListener('keydown',e=>{if(e.key==='Escape'&&!menu.matches(':popover-open'))panel.hidden=true})
render()