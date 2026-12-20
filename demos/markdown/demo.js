const native = location.pathname.endsWith("native.html")
const names = native ? ["简约","层次","紧凑"] : ['松石','书页','极客','鸢尾']
const body = document.body
body.innerHTML = `<header><b>Felix / Markdown</b><nav>${names.map(n=>`<button>${n}</button>`).join('')}</nav><button id="mode"></button><button id="raw">原文</button></header>
<main><aside>想在日落前后沿江散步拍照，帮我规划一条路线吧。</aside>
<b class="author">✦　Felix</b><article>${content}</article><pre hidden></pre></main>`
const buttons = [...document.querySelectorAll('nav button')]
const article = document.querySelector('article')
const original = article.nextElementSibling
if(native){
  article.className='bubble ai'
  document.querySelector('aside').className='bubble user'
  document.querySelector('.author').textContent='Felix'
}
original.textContent = source
const modeBtn = document.querySelector('#mode')
const rawBtn = document.querySelector('#raw')
function select(i) {
  const anchor = [...article.children].find(el=>el.getBoundingClientRect().bottom>115)
  const top = anchor?.getBoundingClientRect().top
  body.dataset.style = i
  buttons.forEach((btn,j)=>btn.setAttribute('aria-pressed',i===j))
  if(anchor && scrollY) scrollBy(0,anchor.getBoundingClientRect().top-top)
}
buttons.forEach((btn,i)=>btn.onclick=()=>select(i))
select(Number(body.dataset.style))
function dark(on){
  body.dataset.theme = on?'dark':'light'
  if(native) document.documentElement.dataset.theme = body.dataset.theme
  modeBtn.textContent = on?'☀ 浅色':'☾ 深色'
}
dark(matchMedia('(prefers-color-scheme: dark)').matches)
modeBtn.onclick=()=>dark(body.dataset.theme!=='dark')
rawBtn.onclick=()=>{
  article.hidden = !article.hidden
  original.hidden = !article.hidden
  rawBtn.textContent = article.hidden?'预览':'原文'
  scrollTo(0,0)
}
