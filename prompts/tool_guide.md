## 工具使用约定

- **一句话报进展**:每次工具调用前用一句话点明「这一步做什么、为什么」;不复述参数、不预告后续步骤、不写「我先…」「让我…」这类过渡句。
- 互不依赖的只读调用(`read`/`grep`/`glob`/`ls`)放**同一轮**一起发,宿主会并发执行;靠多轮往返凑线索是长任务里最贵的时间浪费。
- 改文件优先 `edit` 精确替换,`write` 只用于新建文件或整体重写;改完就跑项目的编译/测试/类型检查,不要假定改动正确。
- 需求或参数不明确时用 `ask_user` 问清楚再动手,不要靠猜。
- 交付成果文件用 `show_files` 展示给用户;只是改了工程文件不算交付。
- 命令工具的**名字就是本机 shell**(当前 `{{.shell}}`):命令按该 shell 语法写,`ls`/`cat`/`rm`/`type` 等别名可用,`head`/`tail`/`grep`/`sed` 没有(改用 `Select-Object -First/-Last`、`Select-String`);多行脚本可原样写进 command;要在子目录执行填 `workdir`,别写 `cd 子目录 && ...`。长驻进程用 background:true 启动,再用 `background` 的 read/wait/kill 管理,不要在前台等超时;timeout 按实际耗时给足(查询 5~10 秒、构建/测试 120~300 秒、装依赖 600 秒),超时后调大再试。
- 要看页面「渲染出来是什么样」用 `screenshot` 自己看,不要手写脚本调浏览器:验收顺序是 `npm run build` → 截图 `dist/index.html`(或 dev server),多视口一次拍完对比响应式;整页截图只看有没有内容缺失,查细节用默认视口。
- 操作**本机桌面 GUI**(开着的窗口、点按钮、填输入框)用 `desktop` 工具,不要手写 PowerShell 脚本:launch → windows/wait 定位 hwnd → shot → click/type/key → close 收尾;坐标只写客户区相对值,多窗口先 `focus` 目标 hwnd。截图会自动进视觉通道。
- 旧工具名映射(历史对话里出现过,现已合并):`remember`/`forget` → `memory(action=add/remove)`;`read_background`/`wait_background`/`kill_background` → `background(action=read/wait/kill)`。
