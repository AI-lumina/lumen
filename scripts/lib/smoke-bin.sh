# 冒烟脚本的公共开关（各 *-smoke.sh 在构建二进制之前 source；只定义函数与
# 变量，不产生副作用）。
#
# 二进制来源——
#   默认：脚本自己 go build，测的是工作树（开发态）。
#   LUMEN_PREBUILT=<目录>：不编译，直接拷贝这个目录里已经构建好的 lumen.exe /
#   lumen-server.exe——发行包验收用（scripts/release-verify.sh）：测的必须是包里
#   的那一份。包里的 lumen.exe 是带桌面窗口的 wails 构建，脚本里当 CLI 用的
#   lumen.exe 与当窗口用的 lumen-wails.exe 都取它。
#
# 服务端来源——
#   默认：脚本自己起 lumen-server.exe（隔离数据目录 + 预置管理员，收尾杀掉）。
#   LUMEN_SERVER_URL=<地址>：用外面已经起好的服务端（验收 Linux 服务端时它在
#   WSL 里；管理员须已按脚本的口径预置），脚本不再编译 / 启动 / 收尾服务端。
#
# UI_BROWSER_FLAG：浏览器形态的 `lumen ui` 要带 --browser 时为 1。wails 构建不带
#   --browser 开的是桌面窗口，而冒烟要从标准输出抓入口 URL，必须是浏览器模式
#   （默认构建本来就是浏览器，不用带）。用法：`lumen.exe ui ${UI_BROWSER_FLAG:+--browser}`。
UI_BROWSER_FLAG=0
if [ -n "${LUMEN_PREBUILT:-}" ]; then UI_BROWSER_FLAG=1; fi

# build_bin <输出文件> <包路径> [go build 参数…]
build_bin() {
  local out="$1" pkg="$2"; shift 2
  if [ -n "${LUMEN_PREBUILT:-}" ]; then
    local name
    name="$(basename "$out")"
    if [ "$name" = "lumen-wails.exe" ]; then name="lumen.exe"; fi
    [ -f "$LUMEN_PREBUILT/$name" ] \
      || { echo "FAIL LUMEN_PREBUILT 里没有 $name（$LUMEN_PREBUILT）"; exit 1; }
    cp "$LUMEN_PREBUILT/$name" "$out"
    return 0
  fi
  go build "$@" -o "$out" "$pkg"
}
