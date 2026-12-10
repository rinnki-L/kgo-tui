# 酷狗概念版（lite）API 协议参考

酷狗没有公开 API。本文记录的是**逆向实现**的协议，不是官方文档；所有路径、参数、常量都来自上游 Node 实现 `MakcRe/KuGouMusicApi`（MIT），并随上游源码变化。上游快照：commit `795b67b`，2026-12-05。

## 1. 来源与范围

- 上游：`MakcRe/KuGouMusicApi`（MIT）。本文只引用文件路径，不复制其代码，也不写签名盐值、AppSecret、Token 等敏感常量；需要这些值时去上游对应文件取。
- 上游是 Node/Express 服务；kgo-tui 只把它当**协议参考**，用 Go 原生实现子集，Node 不进运行时、不随包发布。
- v1 只做概念版 `platform=lite`。标准版（`platform` 为空）的 Token、Cookie、签名盐、部分端点参数与概念版不通用，不要混用。
- 本文不含 UI 布局、键位与 Go 包结构；这些见 `ui-ux.md`、`architecture.md`、`features.md`。
- 上游部分模块内嵌了硬编码 Cookie/会话（用于作者自测），属于敏感数据，**不得照搬**。
- 本文覆盖 v1 与 phase 2 的端点。v1 实际调用：设备注册、二维码登录、每日推荐、搜索、取链、歌词、我的歌单（读/加删歌/收藏）、资料/VIP 只读；私人 FM、探索发现、歌手/专辑/榜单、播放历史为 phase 2，先记录协议、不进入 v1 验收。评论、云盘、MV、直播、标准版端点不接。

## 2. 概念版 lite 身份

上游 `util/config.json` 区分两套身份：

| 项 | 概念版 lite | 标准版 |
|---|---|---|
| `appid` | `3116` | `1005` |
| `clientver` | `11440` | `20489` |
| 签名盐 | 概念版盐 | 标准版盐（`util/helper.js`） |

以上数值是“上游当前版本”，必须随上游更新；客户端升级后 `clientver` 可能上调。概念版 App 5.3.21 的 versionCode 实测为 `11621`，部分新版端点对低版本静默返回空数据，因此存在**按端点覆盖**：

kgo-tui 内嵌上游公开常量作为默认签名盐（`internal/kugou/constants.go`），来源 commit `795b67b`；仍可用 `KGO_*` 环境变量或 ldflags 覆盖，覆盖顺序为环境变量 > ldflags > 内嵌默认。文档不复制盐值。

| 端点族 | 覆盖值 | 依据 |
|---|---|---|
| 搜索 song/album | `clientver=201` | `module/search.js`（lite 分支） |
| 概念版发现卡片、听歌历史上传 | `appid=3116`、`clientver=11621`、概念版固定盐 | `util/discovery_cards.js`、`module/youth_playhistory_upload.js` |
| 首页刷歌 | `clientver=20809`、`platform=android` | `module/home_discover.js` |
| 取播放地址 `/v5/url` | `clientver=11430`、`version=11430`、`pid=411`、`page_id=967177915` | `module/song_url.js` |
| 取 auth / auth 取链 | `clientver=11561`、`module_id=51` | `module/song_auth.js`、`module/song_url_auth.js` |

取链的 lite 专属参数：`page_id=967177915`、`pid=411`、`ppage_id` 默认 `356753938,823673182,967485191`（标准版分别是 151369488、2、另一组值）。这些是播放票据的一部分，不要用标准版值替代。

概念版 Token 只能配概念版 appid/盐使用；用标准版 Token 调 lite 端点通常返回 `20010`/`20018`。

## 3. 请求管线

上游所有请求经 `util/request.js` 的 `createRequest`，Go 侧应对齐同一顺序，否则签名/风控会失败。

### 3.1 默认参数与请求头

默认注入 query 参数：`dfid`、`mid`、`uuid='-'`、`appid`、`clientver`、`clienttime`（秒），有登录态时追加 `token`、`userid`。`uuid` 实际固定为 `-`，不要把它当成设备 UUID。

默认请求头：`User-Agent`（Android 客户端串）、`dfid`、`clienttime`、`mid`，以及 `kg-rc`/`kg-thash`/`kg-rec`/`kg-rf` 四个内部固定头（值见上游 `util/request.js`，不进文档）。部分模块用 `clearDefaultHeaders` 只用自己声明的头；`clearDefaultParams` 则完全接管 query（发现卡片代理就是这种）。

Cookie 以对象形式在模块间传递，来源是请求 Cookie、query/body 里的 `cookie` 串、`Authorization` 头。上游服务端不写入浏览器 Cookie，`Set-Cookie` 用于把 `token`/`userid`/`dfid` 等回传给调用方。

### 3.2 签名

| 类型 | 用途 | 输入 |
|---|---|---|
| `android`（默认） | 绝大多数网关端点 | 参数按 key 排序，拼 `k=v` 后接请求体字符串，前后夹盐，MD5 小写 hex；对象值先 `JSON.stringify` |
| `web` | 二维码、H5 登录 | 参数串按**整串**排序（先拼 `k=v` 再 sort），POST body 拼进签名 |
| `register`（上游登记类型，kgo-tui 未用） | `register_dev` | 只取参数**值**排序，前后夹固定盐；当前实现改用 `android`，见下 |
| `cloudlist` | 云歌单加密协议 | 见 §3.4 |

要点：

- **JSON 键序参与签名**：`JSON.stringify` 的输出顺序就是签名里的顺序；Go 侧必须用有序结构或固定字段顺序，不能用无序 `map` 直接序列化。
- GET 没有请求体，签名里 body 位置为空串；POST 必须把实际发送的 body 字节原样拼入。
- `encryptKey: true` 会在签名前先算 `key = signKey(hash, mid, userid, appid)`（lite/标准版盐不同），再对含 `key` 的参数整体签名。
- 上游代码判断的字段名是 `notSignature`；`module/song_url.js`、`module/search_lyric.js` 传的是 `notSign`，字段名不匹配，所以这两个请求**实际仍会签名**。移植时不要“修正”这个行为。
- `cloudlist` 在 `createCloudRequest` 内完成，不走普通签名。
- `register_dev` 在 kgo-tui 中**实际使用 `android` 签名**（`internal/kugou/device_register.go:RegisterDevice` 的 `Sign: SignAndroid`），请求体为 AES 密文。上游另有 `register` 类型；是否应改用该类型，以抓包/上游实现为准，**register 类型待验证**。

### 3.3 响应 envelope

业务响应通常是 `{ status, error_code, data, ... }`：`status=1` 且 `error_code=0` 为成功；`status=0` 或 `error_code!=0` 为失败。上游 `request.js` 对失败请求返回 HTTP 502，成功 HTTP 200，因此**不能只看 HTTP 状态码**判断业务成功。

例外：歌词服务的 `search/lyric`、`lyric` 返回 `status=200`/`errcode=200`，且字段在顶层，没有统一 `data` 包裹（`module/lyric.js`）。解析层要按服务分别处理。

### 3.4 云歌单加密协议

`module/playlist_update.js`、`playlist_tracks_sort.js` 以及 `playlist_del.js`、`register_dev.js` 使用两套相近但不同的 AES/RSA 流程（实现见 `util/crypto.js`）：

- `createCloudRequest`：`key = MD5(appid + appkey + clientver + clienttime)`；`p = RSA_PKCS1({"aes","uid","token"})` 转大写 hex；body 用 `MD5(aes)[0:16]` 作 key、`[16:32]` 作 IV 做 AES-CBC，响应同样解密。走 gateway + `x-router: cloudlist.service.kugou.com`。
- `playlistAesEncrypt`/`playlistAesDecrypt`：随机 6 字符生成 AES key/IV，body 为 base64 密文；`p = RSA_PKCS1({aes,uid,token})` 大写 hex；响应按 base64 解密。`playlist_del`、`register_dev` 用这套。
- lite 与标准版使用不同的 RSA 公钥与 appkey（`util/request.js` 的 `CLOUDLIST_CONF`）。概念版必须用 lite 公钥，不能回退到标准版。

### 3.5 缓存与代理

- 上游 Express 对状态 200 的 GET/POST 响应做 **2 分钟**内存缓存；想绕过缓存要加不同的 `timestamp` 参数（`server.js` 注释）。
- kgo-tui 侧：推荐/FM/榜单可做 30–120 秒内存缓存；**播放 URL 不缓存**；写操作不进缓存、不重试。
- 代理：环境变量 `KUGOU_API_PROXY`（仅 http/https，可带账号密码），CLI 也有 `--proxy`。Go 侧用 `http.Transport.Proxy` 对齐即可。

## 4. 设备身份

上游用一组“设备指纹”换 `dfid`，之后所有请求都带它：

- `KUGOU_API_GUID`：UUID v4（建议固定）；若是合法 v4，上游先取 MD5 再用于 mid。
- `mid`：对**处理后的 guid**取 `MD5`，把 32 位 hex 当作 128 位大整数转十进制字符串（`util/util.js:calculateMid`）。不是随机数；GUID 是 v4 时实际是 `MD5(MD5(UUID))`，必须与 GUID 对应。
- `KUGOU_API_DEV`：10 位大写字符串；`KUGOU_API_MAC`：默认 `02:00:00:00:00:00`。
- `KUGOU_API_WEBGL`：WebGL 指纹哈希；Node 端随机 uint64 十进制，浏览器端用 FNV-1a 64 位。仅用于 SSA 行为指纹，不参与普通签名。
- `dfid`：`POST https://userservice.kugou.com/risk/v3/r_register_dev` 返回；body 是设备信息 AES 密文，query 带 `part=1&platid=1&p=...`。**取播放地址前必须先有 dfid**，否则会提示“本次请求需要验证”。
- 环境变量与 CLI：`platform`、`KUGOU_API_GUID`、`KUGOU_API_DEV`、`KUGOU_API_MAC`、`KUGOU_API_WEBGL`、`KUGOU_API_PROXY`；CLI `--platform/--guid/--dev/--mac/--proxy/--port` 覆盖环境变量（`util/runtime.js`）。

kgo-tui 持久化：GUID/DEV/MAC/WEBGL/dfid 写入 `~/.config/kgo-tui/device.json`（或并入设置），首次生成后固定；文件权限 `0600`，日志里只出现“设备已注册”，不打印 dfid 全值。

## 5. 登录与会话

### 5.1 扫码登录（v1 主路径）

1. `GET https://login-user.kugou.com/v2/qrcode`（上游路由 `/login/qr/key`）：生成二维码 key（响应 `data.qrcode`，另含可直接用的 `data.qrcode_img`）。请求用 `appid=1001`、`type=1`、`plat=4`、`srcappid=2919`，web 签名；`qrcode_txt=https://h5.kugou.com/apps/loginQRCode/html/index.html?appid=<平台 appid>&`，概念版平台 appid 为 `3116`（标准版 `1005`）。
2. 本地渲染二维码：内容是 `https://h5.kugou.com/apps/loginQRCode/html/index.html?appid=<平台 appid>&qrcode=<key>`。**`appid` 不能省**——服务端返回的 `qrcode_img` 解码结果就是这条完整 URL；缺 `appid` 时手机扫码进入 H5 登录页后无法完成授权（上游 `login_qr_create` 生成的 URL 缺该参数，属上游缺陷，不能照抄）。终端直接用 QR 库编码该 URL，不必请求 `login/qr/create`。
3. 轮询 `GET https://login-user.kugou.com/v2/get_userinfo_qrcode`（上游路由 `/login/qr/check`）：`plat=4`、`appid=3116`（标准版 1005）、`srcappid=2919`、`qrcode=<key>`、`dev=<KUGOU_API_DEV>`，web 签名。状态机：`0` 过期、`1` 待扫码、`2` 已扫码待确认、`4` 授权成功。
4. `status=4` 时响应 `data.token`/`data.userid`；上游同时把这俩写入 Set-Cookie。Go 侧直接读 body，保存会话。
5. 轮询间隔 1.5–2 秒，`0` 立即停止并提示重新生成；网络错误退避，但不能无限重试。整个流程是只读，允许自动重试轮询，**不要自动重试登录提交**。
6. 二维码本地有效期按 **2 分钟** 处理（`internal/kugou/client_auth.go:qrTTL`）；key 响应未返回服务端过期时间，该 TTL 是 H5 登录页约定，**待验证**。真机登录已确认该 URL 结构可完成授权；终端不易扫时账号页 `e` 导出同内容 PNG、`u` 显示完整链接，导出文件固定为 `<CacheDir>/kugou-login-qr.png`（0644，不含 key）。

`login/qr/authorize`（`/v2/scan` → `/v2/authorize`）是“已登录设备给新设备授权”，不是本机登录必需，可 phase 2。

### 5.2 短信登录（phase 2）

1. `POST https://login.user.kugou.com/v7/send_mobile_code`，`businessid=5&mobile=<号码>&plat=3`，60 秒节流。
2. `POST https://loginserviceretry.kugou.com/v7/login_by_verifycode`：手机号/验证码先用 AES 加密，再 `pk = RSA({clienttime_ms,key})` 大写 hex；lite 额外带 `t1`、`t2`、`dfid`、`dev`、`gitversion`（`module/login_cellphone.js`）。
3. 成功响应 `data.secu_params` 用同一 AES key 解密，得到 token；同时取 `userid`、`vip_type`、`vip_token`、`t1`。`t1` 是后续刷新的凭据，必须保存。
4. 常见错误：`20020` 验证码失效、`20021` 验证码错误、`34182` 验证码错误/失效、`34175` 一个手机号绑多个账号（需附带 `userid`）。

### 5.3 刷新与退出

- 刷新：`POST http://login.user.kugou.com/v5/login_by_token`，`p3 = AES({clienttime, token})`（lite 用 lite key/iv），带 `dfid`、`dev`、`t1`，返回新 `token`/`userid`/`vip_type`/`vip_token`（`module/login_token.js`）。启动时若 token 临近过期或接口返回 `20017/20018` 再刷新，不要每次启动都刷。
- 概念版登录返回的 `t1`、`vip_token` 是概念版会话的一部分；标准版 token 不能拿来刷新。
- 退出登录：清内存会话、删持久化文件、取消二维码轮询与在途请求、清空需要登录的页面缓存（我的歌单/VIP/喜欢）。不调用远端登出端点（上游也没有）。
- 持久化：会话单独存 `~/.config/kgo-tui/session.json`（`token`、`userid`、`vip_type`、`vip_token`、`t1`），权限 `0600`；日志与错误信息里绝不出现 token、cookie、播放 URL。

## 6. 端点清单

下表只列上游源码确认过的路径。`gateway` = `https://gateway.kugou.com`；“设备态”指最小要求：`dfid` 来自 §4，登录态指 `token+userid`。标“待验证”的字段/行为不要写成既定契约。私人 FM、探索、歌手/专辑/榜单、播放历史属于 phase 2；v1 不调用，但保留协议记录。

| 页面/用途 | 方法 | host+path（含 x-router） | 关键参数 | 需要的登录/设备态 | 关键返回字段 | 备注 |
|---|---|---|---|---|---|---|
| 设备·注册 dfid | POST | `userservice.kugou.com/risk/v3/r_register_dev` | `part=1`、`platid=1`、`p=RSA({aes,uid,token})`；body=AES 密文 | 设备 | `data.dfid` | 请求前必须注册；写操作失败不重试 |
| 登录·二维码 key | GET | `login-user.kugou.com/v2/qrcode` | `appid=1001`、`type=1`、`plat=4`、`qrcode_txt`（含平台 appid 3116）、`srcappid=2919` | 设备 | `data.qrcode`、`data.qrcode_img` | web 签名；二维码 URL 必须带 `appid` |
| 登录·二维码轮询 | GET | `login-user.kugou.com/v2/get_userinfo_qrcode` | `plat=4`、`appid=3116`（标准版 1005）、`srcappid=2919`、`qrcode`、`dev` | 设备 | `data.status`（0/1/2/4）；4 时 `data.token/userid` | web 签名；1.5–2s 轮询 |
| 登录·二维码授权 | POST | `login-user.kugou.com/v2/scan` → `/v2/authorize` | body `plat,userid,token,qrcode,type=1`；query `appid,srcappid,clientver` | 已登录 | `status`、`data.userid` | 给别的设备授权，非本机登录 |
| 登录·发短信 | POST | `login.user.kugou.com/v7/send_mobile_code` | `businessid=5`、`mobile`、`plat=3` | 设备 | `status` | 60s 节流 |
| 登录·短信登录 | POST | `loginserviceretry.kugou.com/v7/login_by_verifycode` | `params`、`pk`、`mobile`(掩码)、`t1/t2`、`dfid`、`dev`、`gitversion` | 设备 | `data.secu_params`→token、`userid`、`vip_type`、`vip_token`、`t1` | lite 专属 t1/t2；phase 2 |
| 登录·刷新 | POST | `login.user.kugou.com/v5/login_by_token` | `p3`、`params`、`pk`、`dfid`、`dev`、`t1`、`userid` | 登录 | 同短信登录 | lite key/iv 与标准版不同 |
| 推荐·每日推荐 | POST | `gateway/everyday_song_recommend`（`everydayrec.service.kugou.com`） | `platform=ios`（默认） | 免登录（需 dfid） | `data.song_list[].hash/album_id/album_audio_id/mixsongid/singerinfo/filename`、`data.creation_date`、`data.song_list_size` | 上游另有 `/everyday/api/v1/get_history` 取历史 |
| 推荐·私人 FM | POST | `gateway/v2/personal_recommend`（`persnfm.service.kugou.com`） | `action=login/play/garbage/click_red/…`、`mode`、`hash`、`songid`、`playtime`、`remain_songcnt`、`mark_list`、`song_pool_id`、`platform` | 免登录可取歌；红心/同步需登录 | `data.song_list[].hash/album_audio_id/mixsongid` + `tracker_info{auth,module_id,open_time}`、`data.mark_list`、`data.sync_point` | 用 `signParamsKey` 生成 `key`；`platform=ios` 可免 `u_info` |
| 推荐·FM 歌单 | POST | `gateway/v1/app_song_list_offset`（`fm.service.kugou.com`） | `data[{fmid,fmtype,offset,size}]`、`get_tracker=1` | 免登录 | `data`（歌曲列表） | 需 fmid；`fm/class` 取分类 |
| 推荐·FM 推荐池 | POST | `gateway/v1/rcmd_list`（`fm.service.kugou.com`） | `appid/clientver/mid/key`、`rcmdsongcount=1` | 免登录 | `data` | 备用入口 |
| 探索·首页刷歌 | POST | `papi.kugou.com/homediscoverrec/v1/client/home_discover_rec` | body `support=only_song`、`pagesize`、`today_play_num`、`recall_type`；query `module_key,module_id=1,platform=android,clientver=20809` | 免登录 | `data.items[]`（`item_id/item_type/song_info/extra`） | clientver 低于约 20489 会返回空列表 |
| 探索·发现卡片 | POST | `gateway/card/v1/pxy/youth_recommend`（历史 `/listen`） | body `{requests:[...]}`；query `appid=3116,clientver=11621,dfid,mid,token,userid,signature` | 部分卡片需登录 | `data.responses[].body`（JSON 字符串）、`data.card_rank` | 每轮最多 3 张；概念版固定身份与盐。实网 13 张卡：3107（AI 免费听）歌曲在 `data.list`（与 `song_list` 同结构，需回落）；3104 子接口 `status=200` 且 `data.list` 是**频道**（非歌曲，当前按空卡片处理，是否展示待确认） |
| 搜索·歌曲 | GET | `gateway/v2/search/song`（`complexsearch.kugou.com`） | `keyword`、`page`、`pagesize=30`、`platform=AndroidFilter`、`iscorrection=1`、`clientver=201` | 免登录 | `data.lists[].FileHash/SongName/SingerName/AlbumID/MixSongID/Privilege/PayType/trans_param`、`data.total` | 响应字段为大写；`tag=em` 返回高亮；`total` 缺失时按本页是否满页推断 `hasMore`；`MixSongID` 同时作为取链 `album_audio_id` 与 `MixID`（`internal/kugou/client_content.go:Search`） |
| 搜索·专辑 | GET | `gateway/v1/search/album`（`complexsearch.kugou.com`） | `keyword`、`page`、`pagesize=20`、`category=1`、`sorttype`、`clientver=201` | 免登录 | `data.lists[].albumid/albumname/singer/singerid/songcount` | sorttype 1=最新 |
| 搜索·歌手 | GET | `gateway/v1/search/author`（`complexsearch.kugou.com`） | `keyword`、`page`、`pagesize=30`、`albumhide=0`、`nocollect=0` | 免登录 | `data.lists[].AuthorId/AuthorName/Avatar/FansNum` | 该分支不强制 clientver=201 |
| 搜索·歌单 | GET | `gateway/v1/search/special`（`complexsearch.kugou.com`） | 同上（`type=special`） | 免登录 | `data.lists[].specialid/gid/specialname/collect_count` | `global_collection_id` 需另行构造/从推荐列表取 |
| 搜索·建议 | GET | `gateway/v2/getSearchTip`（`searchtip.kugou.com`） | `keywords`、`MusicTipCount=10`、`AlbumTipCount`、`CorrectTipCount`、`MVTipCount`、`radiotip=1` | 免登录 | `data[].RecordDatas[].HintInfo` | 搜索框防抖后调用 |
| 搜索·热搜 | GET | `gateway/api/v3/search/hot_tab`（`msearch.kugou.com`） | `navid=1`、`plat=2` | 免登录 | `data.list[].name/keywords` | 空搜索页展示 |
| 搜索·综合 | GET | `gateway/v6/search/complex`（`complexsearch.kugou.com`） | `platform=AndroidFilter`、`keyword`、`page`、`pagesize=30`、`cursor=0` | 免登录 | `data.lists[].type/total/lists[]` | **实网已验证**：`status=1` 正常返回 12 个分区（song/mv/collect/program/album/author 有数据；othersearch/similar/applet/musicphoto/ksong/talent 本批为空），**不是 `20006` 签名失败**。分区类型原样保留，未知类型不丢弃。是否默认启用由 UI 决定，协议层可用 |
| 歌词·搜索 | GET | `lyrics.kugou.com/v1/search` | `hash` 或 `keywords`、`album_audio_id`、`duration`、`man=no` | 免登录 | 顶层 `candidates[].id/accesskey/krctype/transuid` | 无 `data` 包裹；`clearDefaultParams` |
| 歌词·下载 | GET | `lyrics.kugou.com/download` | `ver=1`、`client=android`、`id`、`accesskey`、`fmt=krc/lrc`、`charset=utf8` | 免登录 | `content`（base64）、`contenttype`、`fmt` | `contenttype=0` 为 KRC；解码见 §7 |
| 播放·取地址 | GET | `gateway/v5/url`（`trackercdn.kugou.com`） | `hash`、`album_id`、`album_audio_id`、`quality`、`free_part`、`IsFreePart=0`、`pid=411`、`page_id=967177915`、`ppage_id`、`clientver=11430`、`version=11430`、`cmd=26` | 需 dfid；VIP 音质需登录 | `url[]`、`backupUrl`、`fileSize`、`extName`、`timeLength`、`bitRate`、`fileHead`、`priv_status`、`hash_offset.end_byte` | `encryptKey` 生成 `key`；`free_part` 时按 `hash_offset.end_byte` 收窄 `Size`；`ExpiresAt` 由 URL 的 `ct` + 1h 推断（时长待实测）；不缓存 URL；**Hi-Res 明文链路可用**：`quality=high` 对带 `hash_high` 的曲目实测返回 flac（65MB，HTTP 可达），无该档时服务端拒绝降级回 mp3，客户端按不可用处理，不静默改档 |
| 播放·新版取地址 | POST | `gateway/v6/priv_url`（`tracker.kugou.com`） | `resource{album_audio_id(字符串),hash}`、单值 `quality`（逐档一次）`tracker_param.key/viptoken`、`vip` | 登录 + VIP | `data[]`（每档一项，含 `quality/status/privilege/pay_type/fail_process/info`） | **实网明细全为加密**：8 首 × 4 档的 `info` 只给 `en_tracker_url`（`mgg`/`mflac`、`en_ekey` 约 960 字符），明文条目 0，只能查档位可用性，不能取可播地址。`album_audio_id` **必须发字符串**，发数字稳定返回 `status=0,error_code=20010`（与未登录同码）。`qualities[]` 数组只回第一条且 `high` 会漂移成 `flac`，须按 `quality` 单值逐档请求、按响应 `quality` 去重合并。`privilege>0` 不是付费标志（可播条目常为 8/10），付费/拦截按 `fail_process != 0 或 pay_type > 0` 判定，与 §8 的 `fail_process` 口径一致 |
| 播放·取 auth | GET | `gateway/v1/authorization`（`trackercdngz.kugou.com`） | `auth`、`module_id=51`、`album_audio_id`、`hash`、`clientver=11561` | 登录 | `data.auth`、`data.open_time` | `auth` 先由 `/user/verify` 取 |
| 播放·auth 取链 | GET | `gateway/tracker/v5/url` | 同取地址 + `auth`、`open_time`、`need_ogg=1`、`module_id=51` | 登录 | 同取地址 | 概念版免费听/AI 场景；phase 2 |
| 歌单·我的歌单 | POST | `gateway/v7/get_all_list`（`cloudlist.service.kugou.com`） | body `userid,token,total_ver=979,type=2,page,pagesize`；query `plat=1,userid,token` | 登录 | `data.lists[]`（`listid/name/count/global_collection_id/musiclib_id/list_create_gid`，待登录态固化） | 我的歌单一页拉完再分页取歌；`musiclib_id` 是**数字 0 而非缺失**，判专辑须按 `!=0`，否则会过滤掉全部歌单；`list_create_gid` 是收藏歌单原始作者的 `global_collection_id` |
| 歌单·详情 | POST | `gateway/v3/get_list_info`（`pubsongs.kugou.com`） | body `data=[{global_collection_id}]`、`userid`、`token` | 免登录 | `data[].listid/name/count/list_ver/global_collection_id/intro/pic` | 多个 id 用逗号拆成数组 |
| 歌单·歌曲（公开） | GET | `gateway/pubsongs/v2/get_other_list_file_nofilt` | `global_collection_id`、`page`、`pagesize=30`、`begin_idx`、`plat=1`、`type=1`、`mode=1`、`extend_fields` | 免登录 | `data.songs[].fileid/mixsongid/album_id/hash/timelen/singerinfo/albuminfo`、`data.count` | 只能翻已公开歌单；**收藏歌单曲目必须用 `list_create_gid` 走此接口**（见下行）；本次只验证 `type=1,mode=1` |
| 歌单·歌曲（我的） | POST | `gateway/v4/get_list_all_file_v3`（`cloudlist.service.kugou.com`） | `listid`、`userid`、`token`、`type`、`page`、`pagesize=300`、`allplatform=1` | 登录 | `data.songs[]`（fileid 等，待固化）、`data.list_ver` | 仅自建/收藏歌单；**他人/收藏歌单在此恒返回空 `info`**（`count=0`，`type=0/1` 都一样），须改走公开接口 `/v2/get_other_list_file_nofilt` 并带原始作者 `list_create_gid`（用自己 id 同样为空） |
| 歌单·新建/收藏 | POST | `gateway/cloudlist.service/v5/add_list` | body `name,type=0/1,source,list_create_userid,list_create_listid,is_pri`；query `last_area=gztx,userid,token`（type=0 时另带 `last_time`） | 登录 | `status`、`data.listid`（待固化） | type 0=新建，1=收藏歌单；均 phase 2 |
| 歌单·删除/取消收藏 | POST | `gateway/v2/delete_list`（`cloudlist.service.kugou.com`） | body=AES`{listid,total_ver,type:1}`；query `key,clienttime,last_area=gztx,p` | 登录 | `status` | 云歌单 RSA；不重试；删除歌单 phase 2 |
| 歌单·加歌 | POST | `gateway/cloudlist.service/v6/add_song` | body `listid,list_ver=0,data[{name,hash,album_id,mixsongid}]`；query `last_time,last_area=gztx,userid,token` | 登录 | `status`、`data` | 加「我喜欢」也走这里 |
| 歌单·删歌 | POST | `gateway/v4/delete_songs`（`cloudlist.service.kugou.com`） | body `listid,userid,token,data[{fileid}],list_ver,type=0` | 登录 | `status` | `fileid` 来自歌单歌曲 |
| 歌单·曲目排序 | POST | `gateway/v1/modify_song_sort`（云歌单加密，x-router `cloudlist.service.kugou.com`） | body `listid,list_ver,type(0 自建/1 收藏),data[{fileid,sort}]`；`sort` 为 0 起连续唯一整数、整表提交；`list_ver` 取自 `/v4/get_list_all_file_v3` | 登录 | `status`、`data.pre_list_ver/list_ver/count/info[].code` | 写操作不重试；缺 `status` 或响应不可解析 → `ErrPlaylistWriteUnconfirmed`，逐条 `code!=1` → `ErrPlaylistSortRejected`。服务端不校验过期 `list_ver`（传旧值仍 `status=1` 且推进版本），提交后须按回读新版本更新本地；分页未加载全或缺 `fileid` 时拒绝提交，避免打乱未加载曲目；收藏歌单无可信 `fileid`/`list_ver`，拒绝排序。实网只读探针与临时歌单端到端探针已确认顺序回读一致、版本递增 |
| 喜欢·单曲 | — | **无独立端点** | — | — | — | 上游没有 like 模块；用加歌/删歌操作「我喜欢」歌单（见 §11） |
| 用户·资料 | POST | `gateway/v3/get_my_info`（`usercenter.kugou.com`） | body `p=RSA({token,clienttime})`、`userid`、`visit_time`、`usertype=1`；query `plat=1` | 登录 | `data`（昵称/头像/会员字段，登录态固化） | `p` 为大写 hex |
| 用户·信息 | POST | `relation.user.kugou.com/v1/get_my_userinfo` | `p`、`appid`、`mid`、`clientver`、`source=0`、`clienttime`、`uuid`、`userid`、`key` | 登录 | `data` | 需 Host 头；与上者可二选一 |
| 用户·VIP | GET | `kugouvip.kugou.com/v1/get_union_vip` | `busi_type=concept` | 登录 | `data`（概念版会员结构：`product_type/is_vip/is_paid_vip/y_type`；外层键 `busi_vip`/`busi_vip_list` 随版本，待固化） | `svip`=主会员，`tvip`=副会员；只读，不含领取/升级（领取/升级边界见本节后说明，按不做处理） |
| 用户·批量 VIP | POST | `kugouvip.kugou.com/v2/batch_union_vipinfo` | `get_type=2`、`busi_type=concept`、`useridlist≤20`、`kugouid`、`clienttoken` | 可选登录 | `data.busi_vip`（userid→结构 map） | 判断他人/评论作者会员 |
| 历史·上报 | POST | `gateway/playhistory/v1/upload_songs` | body `songs[{mxid,op,ot,pc}],token,userid`；query `plat=3` | 登录 | `status` | 旧版；一次一条 |
| 历史·概念版上报 | POST | `gateway/playhistory/youth/v1/upload_songs` | body `songs[],userid,token,type=1`；query `appid=3116,clientver=11621,signature` | 登录 | `data.bp`、`data.uploaded_mix_ids`、`data.upload_result` | 每批≤100，串行发 |
| 歌手·详情 | POST | `gateway/kmr/v3/author`（`openapi.kugou.com`，`kg-tid=36`） | body `{author_id}` | 免登录 | `data.author_id/author_name/sizable_avatar/fansnums/song_count` | phase 2 |
| 歌手·单曲 | GET | `gateway/openapi/kmr/v2/audio_group/author`（`kg-tid=36`） | `author_id`、`page`、`pagesize≤100`、`sort=1热/2新`、`area_code=all` | 免登录 | `data`（含多作者） | 超过 100 会 `20010` |
| 歌手·专辑 | POST | `gateway/kmr/v1/author/albums`（`openapi.kugou.com`，`kg-tid=36`） | `author_id`、`page`、`pagesize`、`sort`、`category=1`、`area_code=all` | 免登录 | `data[].album_id/album_name/publish_date/cover` | phase 2 |
| 专辑·详情 | POST | `gateway/kmr/v2/albums`（`openapi.kugou.com`，`kg-tid=255`） | body `data=[{album_id}]`、`fields`、`is_buy` | 免登录 | `data[].album_id/album_name/authors/publish_date/intro` | `data` 是数组 |
| 专辑·歌曲 | POST | `gateway/v1/album_audio/lite`（`openapi.kugou.com`，`kg-tid=255`） | `album_id`、`page`、`pagesize`、`is_buy` | 免登录 | `data.total`、`data.songs[].audio_info/base/album_info` | 概念版专用 `lite` 端点 |
| 榜单·列表 | GET | `gateway/ocean/v6/rank/list` | `plat=2`、`withsong=1`、`parentid=0` | 免登录 | `data.info[].rankid/rankname/children`、`extra.resp.all_total` | phase 2；曲目数在 `extra.resp.all_total`（实测 500）。`song_total` 常缺失，**不可回退 `play_times`**（那是播放次数，会把 10708320 当成曲目数） |
| 榜单·歌曲 | POST | `gateway/openapi/kmr/v2/rank/audio`（`kg-tid=369`） | `rank_id`、`rank_cid`、`page`、`pagesize`、`type=1` | 免登录 | `data.songlist[].album_audio_id/album_id/audio_info.hash_128` | 顶层无 `hash`；`audio_info` 只给分档时长 `duration_128/320/flac/high`，没有通用 `duration`/`timelength`，时长取任一档回落 |
| 新歌·速递 | POST | `gateway/musicadservice/container/v1/newsong_publish` | `rank_id`（tab）、`page`、`pagesize`、`user_id`、`area_code` | 免登录 | `data`（数组；越界时是空对象 `{}`） | tab：0/21608/28/24045/24047 |
| 歌单·分类 | POST | `gateway/pubsongs/v1/get_tags_by_type` | `tag_type=collection`、`tag_id=0`、`source=3` | 免登录 | `data`（两层） | 探索页筛选；实网是**父分类 + `son[]` 叶子**两层（6 父 / 90 叶），`data` 本身是数组，只有叶子 `tag_id` 能用于分类歌单，父 id 恒返回 0 条 |

**VIP 领取/升级边界（调研 `99e94a7`，详见 `docs/vip-claim-research.md`）**：上游另有领取 `POST gateway.kugou.com/youth/v1/recharge/receive_vip_listen_song`、升级 `POST gateway.kugou.com/youth/v1/listen_song/upgrade_vip_reward`、查询本月领取记录 `GET gateway.kugou.com/youth/v1/activity/get_month_vip_record`、活动期 `GET gateway.kugou.com/youth/v1/ut/get_period_info` 等端点（`/youth/v1/ad/play_report` 只是 30 秒广告播放上报，不是领取）。领取/升级属**活动/任务制**，调用会**改变账号会员状态**、**无幂等**，且上游把它们自标为**测试接口**。因此 kgo-tui **不自动领取/升级**：只做只读会员状态展示并引导用户去官方 App；若未来要做，须用户显式点击确认、单次请求、不自动重试。

v1 搜索只用 `song` + `special`；专辑、歌手、建议、热搜属于 phase 2（或搜索框增强），不要提前接。

`/v6/search/complex` 已实网验证可用（见上表），但综合搜索不是 v1 主路径，默认是否启用由 UI 决定；`/v3/search/mixed` 仍按 `module/search_mixed.js` 待补。

## 7. 歌词

- 先 `search/lyric` 拿 `id` + `accesskey`（每个候选一套）；再用 `lyric?id=&accesskey=&fmt=krc|lrc` 下载。
- 响应 `content` 是 base64；`contenttype=0` 表示 KRC，非 0 或 `fmt=lrc` 时直接 base64 解码就是 LRC 文本。
- KRC 解码（`util/util.js:decodeLyrics`）：base64 解码 → 丢掉前 4 字节文件头 → 与 16 字节固定 key 循环 XOR → zlib inflate → UTF-8。Go 用 `compress/zlib` 即可，不需要 pako。固定 XOR key 在上游文件里，文档不复制。
- 解码后开头常有 UTF-8 BOM；行级元数据是 `[ti:]`/`[ar:]`/`[total:]`/`[offset:]` 等类 LRC 标签；`[language:<base64>]` 是 base64 JSON 的语言/翻译信息，实测常为空数组，具体语义待验证。
- 逐字时间轴格式：`[行起始ms,行时长ms]<字偏移ms,字时长ms,标志>字...`。按 `<...>` 切分即可得到每个字的起止时间；不需要的字符（如空白）也会出现。
- 翻译/罗马音：`search/lyric` 的候选带 `krctype`、`transuid`、`transname`、`parinfo`，翻译是独立候选；上游 `lyric` 模块**不做合并**。v1 建议只显示原文 KRC，翻译作为 phase 2，且需实测候选配对规则。
- 歌词接口不需要登录，但需要正确 `hash/album_audio_id/duration`（取自歌曲对象）；字段不全时先按 `keywords` 搜。

## 8. 播放 URL

- lite 取链固定 `page_id=967177915`、`pid=411`、`ppage_id=356753938,823673182,967485191`，并带 `encryptKey`（`internal/kugou/client_content.go:SongURL`）；不要换成标准版值。
- 音质参数：`128`、`320`、`flac`、`high`（无损）、`super`（DSD）、`viper_atmos`、`viper_clear`、`viper_tape`；魔法音质 `piano`、`acappella`、`subwoofer`、`ancient`、`surnay`、`dj`（上游会拼成 `magic_*`）。v1 只用 `128`/`320`/`flac`。
- 扩展名不固定：`/v5/url` 的 `128` 实测可返回 mp3；带 `need_ogg=1` 的 auth 取链会返回 ogg。解码层按 `extName` 与实际字节判断，不要假设 mp3，也不要假设“概念版一定是 ogg”。
- 成功响应（`status=1`）：`url`（lite 为数组）、`backupUrl`、`fileSize`、`extName`、`timeLength`、`bitRate`、`fileHead`、`priv_status`、`std_hash`/`std_hash_time`、`auth_through`。取第一个可连的 `url`，失败再试 `backupUrl`。
- `status` 语义（上游 `docs/ERRORCODES.md`）：`2` = 需要处理（可能风控或购买），看 `fail_process`；`2 + errcode=20028` = 需人机验证；`3` = 禁止访问；`5` = 服务异常（`error` 细分）；`0` = 失败。VIP 歌曲未登录常见 `status=2`、`fail_process=["pkg","buy"]`。
- 试听：`free_part=1`（`IsFreePart=1`）可能返回**片段 URL**（URL 路径含 `p_`，对应 `hash_offset` 的 60s/字节区间），但 `timeLength` 仍是整首长度；必须用 `fileSize`/`hash_offset` 判断，不能信 `timeLength`。kgo-tui 当前固定发 `IsFreePart=0`，并在响应带 `hash_offset.end_byte` 时用它收窄 `AudioSource.Size`（`internal/kugou/client_content.go:SongURL`）。
- URL 时效：URL 路径带日期与 `ct` 时间戳，属于短期签名地址，通常小时级（具体时长待实测）。kgo-tui 由 `inferURLExpiry` 按 `ct + 1h` 推断 `ExpiresAt`（`internal/kugou/client_content.go`），该时长**待实测**。**不要持久化、不要跨会话复用**；播放失败/403 时重新取链。日志里去掉 query，只保留 host/path。
- `song/url` 必须带 `dfid`（`register_dev`）；`free_part` 只对部分歌曲有效。`/song/url/new` 一次返回多音质，但上游注明音频加密暂不可解，v1 不用。
- **Hi-Res（`high`）明文链路**：`/v5/url` + `quality=high` 对带 `hash_high` 的曲目实测返回明文 flac（65MB，HTTP 可达），所以 Hi-Res 不依赖 `/v6/priv_url`；曲目无该档时服务端拒绝降级（回 mp3），客户端按“该音质不存在”处理，不静默改档。
- **`/v6/priv_url` 实网结论**：8 首 × 4 档全部只返回加密条目（`mgg`/`mflac`、`en_ekey`），明文 0 条，因此它只能用来**查档位可用性**，不能取可播放地址；播放仍走 `/v5/url`。可播条目 `_msg` 为 `Allow: the audio is free(copyright)`、`fail_process=0`、`pay_type=0`，`privilege` 常为 8/10——**`privilege>0` 不是付费标志**，付费/拦截按 `fail_process != 0 或 pay_type > 0`（与上文 `status=2` 看 `fail_process` 的口径一致）判定。请求 `high` 而响应条目 `quality=flac` 时按 flac 归类，不能当成 high。部分曲目的 `high` 档只给 `status=1` 但 `info` 无地址（`bitrate=0`、`filesize=0`），该语义**待验证**，当前按“档位不可用”处理。
- VIP/版权失败要在 UI 明确区分“需要登录”“需要概念版 VIP”“该音质不存在”“试听片段”，不要笼统报网络错误。

## 9. 错误与风险

- SSA/验证码：响应头 `ssa-code` 表示需要二次验证；上游 `util/generate_simulate.js` 用贝塞尔鼠标轨迹 + AES-128-CBC + RSA-OAEP 生成 `edt`/`sid`。这是对抗风控的实现，**kgo-tui v1 不移植**：遇到 `20028`/`ssa-code` 就停止请求、提示用户稍后或换网络。若未来要做，必须整体复现（明文格式、固定 IV、RSA 公钥都在上游），半套会失败。
- 常见错误码：`20006` 签名/接口校验失败、`20010` 参数错误或未登录、`20002` 参数不合法、`20017/20018` 登录失效、`20020/20021` 验证码、`20028` 风控、`34182` 验证码无效、`34175` 手机号多账号。`20017/20018` 统一走“清会话 → 提示重新扫码”。
- 写操作（加歌/删歌/新建/删除/上报）**不自动重试**：超时可能已成功，重试会重复加歌或重复计数。失败后让用户手动重试。
- 云歌单 RSA 有 lite/标准版两套公钥与 appkey；用错会返回签名错误。上游部分模块自带硬编码会话，不能当模板。
- 接口会变：同一搜索接口不同 `type` 的字段大小写不一致（song/author 大写、album/special 小写）、`clientver` 门槛、返回空 `{}` 而非空数组（新歌速递）都遇到过。解析要容错，宁可显示“暂无数据”也不要 panic。
- 限流/封禁：控制并发（建议全局 4–6 个在途请求）、搜索防抖、推荐缓存；不要批量扫接口。二维码轮询也不要快于 1.5 秒。
- 法律/ToS：这是非官方逆向实现，仅供学习；音频与歌词版权归酷狗及权利人，不要缓存/分发音频，不要绕过付费，不要用于商业用途。上游 MIT 只覆盖其代码，不覆盖酷狗服务与内容。

## 10. 开发期对拍

1. 固定设备指纹：在 `KuGouMusicApi/.env` 设 `platform=lite`、`KUGOU_API_GUID`（v4）、`KUGOU_API_DEV`（10 位）、`KUGOU_API_MAC`、`KUGOU_API_WEBGL`；同一组值在 Go 侧的 `device.json` 里复用。
2. 启动上游：`platform=lite PORT=3210 node app.js`；先 `curl /register/dev` 拿 dfid，用 cookie jar 保存它，再请求其他端点。
3. 抓 fixture：每个端点保存“脱敏请求 + 响应 JSON”。去掉 `token`、`cookie`、`accesskey`、播放 URL 的 query、`ssa-code` 等；`dfid`/`mid` 可替换成假值，但保持长度/字符集。
4. Go 端 golden test：用固定请求参数对比**签名结果**与**解析后的结构体字段**，不要对比整段 JSON（时间戳、推荐结果会变）。fixture 只进 `testdata/`，不进运行时。
5. 变异测试：把 `clienttime`、`dfid`、`mid` 换成固定值，验证签名是否与 Node 一致；JSON body 的键序要单独测（`{"a":1,"b":2}` 与 `{"b":2,"a":1}` 签名不同）。
6. CI 不依赖 Node：fixture 提交到仓库，测试只跑 Go；需要重新录制时手动执行上述流程，并在 PR 说明上游 commit。

## 11. 待验证

- 「我喜欢」歌单的定位：上游无 like 端点，kgo-tui 计划用 `/v7/get_all_list` 找到「我喜欢」的 `listid`，再用 `add_song`/`delete_songs` 加删；`listid` 是否固定、`type` 取值、返回的 `fileid` 与歌曲的对应关系都需登录态实测。FM 的红心另有 `action=click_red/cancel_red`（`personal_fm.js`），与歌单喜欢不是同一套。
- `/user/playlist`、`/user/detail`、`/user/vip/detail` 的登录态响应字段（本次只验证了未登录错误码 `20010/20018`）。
- `/v6/priv_url` 实网 8 首 × 4 档全部返回加密条目（`mgg`/`mflac`），已确认**当前不能取明文**，只用于查档位；是否在 VIP/特定场景下会返回明文仍待验证，Go 解码未接入。`high` 档只给 `status=1` 但无地址（`bitrate=0`/`filesize=0`）的语义待定，当前按“档位不可用”处理。
- KRC 翻译/罗马音候选如何与主歌词配对（`krctype`/`transuid`/`transname`/`parinfo` 的实际语义与 `[language:]` 的含义）。
- `song/url` 的 URL 实际有效期与 CDN 域名的地域差异；`backupUrl` 是否同寿命。kgo-tui 暂按 `ct + 1h` 推断，需实测。
- `register_dev` 应使用上游 `register` 还是 `android` 签名：kgo-tui 当前用 `android` 可拿到 dfid，上游文档写 `register`，需抓包确认。
- 二维码本地 2 分钟有效期：服务端 key 响应未给过期时间，按 H5 约定处理，需实测。
- `notSign` 与 `notSignature` 的字段名差异是有意还是上游 bug；当前按“仍签名”实现。
- 云歌单 `createCloudRequest` 与 `playlistAesEncrypt` 两条路径在网关侧是否完全等价；`playlist/add` 的返回是否含 `listid`。
- 概念版 `clientver` 的长期取值：11621/20809 是 5.3.21 与首页刷歌的实测值，客户端升级后需重新确认。
- CSCC 播放上报（`d.kugou.com` 的 `/v3/qrydid` → `/v2/gen` → `/v2/post`，`user_listen_report.js`）与听歌等级同步；v1 不接，phase 2 再评估。
- 探索发现 `3104` 卡片：子接口 `status=200` 且 `data.list` 有 9 个**频道**（不是歌曲），当前按空卡片处理；是否在 UI 展示频道入口待确认（取决于 `ui-ux.md`）。`3105`/`3106` 的 `list` 为空是服务端不投放，非解析问题。
- `3107`（AI 免费听）歌曲在 `data.list`，已加回落；`3104`/`3105`/`3106` 的 `list` 项没有歌曲身份字段，解析会跳过，不会误判成歌。
- `/v2/get_other_list_file_nofilt` 的 `type`/`mode` 只验证了 `type=1,mode=1`；其他组合待实测。
