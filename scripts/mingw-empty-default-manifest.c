/* 空对象:顶掉 MinGW 的 x86_64-w64-mingw32/lib/default-manifest.o。
 *
 * GCC 16 的 specs 每次外部链接都会自动带上那个 .o,里面有什么资源都会并进 exe。
 * 它曾被文本编辑器项目换成自己的 editor.rc(记事本图标 + 30 个文件类型图标),
 * 于是所有这套 MinGW 链接的 exe(含 felix)都带记事本图标,自己的 icon.ico 反而被
 * ld 的 .rsrc 合并整块丢掉(`.rsrc merge failure: multiple non-default manifests`)。
 *
 * 重装/升级 MinGW 后重做:
 *   gcc -c scripts/mingw-empty-default-manifest.c -o <mingw>/x86_64-w64-mingw32/lib/default-manifest.o
 */
