# 概念版「领取 / 升级 VIP」端点调研

> 调研日期：2026-12-11。基线：kgo-tui `master` @ `1c0cfb3`；上游快照 `MakcRe/KuGouMusicApi` @ `795b67b`（2026-12-05）。
> 本文只做协议调研与只读验证，**没有调用任何领取、升级、组队写入接口**，也没有改动 `docs/kugou-api.md` 或业务代码。

## 0. 结论

| 能力 | 端点 | 结论 |
|---|---|---|
| 查询当前会员状态 | `GET kugouvip.kugou.com/v1/get_union_vip` | **能安全实现**，已实现（`internal/kugou/client_vip.go`） |
| 查询本月领取记录 | `GET gateway.kugou.com/youth/v1/activity/get_month_vip_record` | **能安全实现**（只读，建议 phase 2 展示） |
| 查询组队活动期 | `GET gateway.kugou.com/youth/v1/ut/get_period_info` | 只读可验证，但签名是活动专属方案，v1 不建议接 |
| 领取一天 VIP | `POST gateway.kugou.com/youth/v1/recharge/receive_vip_listen_song` | **不自动实现；入口提示去官方 App** |
| 升级畅听 VIP | `POST gateway.kugou.com/youth/v1/listen_song/upgrade_vip_reward` | **不自动实现；入口提示去官方 App**，且依赖先领取 |
| 「领取 VIP」`/youth/vip` | `POST gateway.kugou.com/youth/v1/ad/play_report` | 不是领取，只是 30 秒广告播放上报；上游标注“目前不可使用”，不实现 |
| 组队创建 / 加入 | `POST /youth/v1/ut/create_team`、`POST /youth/v1/ut/join_team` | 活动制 + 强副作用，v1 不做 |

**一句话结论：** 领取/升级端点本身**可验证**（上游有源码，且只读接口已实测可用），但它们属于**活动/任务制**，调用会**改变账号会员状态**，上游又把它们标为“测试接口”。因此 kgo-tui 不应静默、自动或在后台调用；v1 的正确做法是**只展示只读状态，领取/升级引导用户去官方 App**。若 phase 2 要做，必须由用户显式点击确认、单次请求、不自动重试。

## 1. 依据与方法

- 仓库现状：`docs/kugou-api.md:173` 只登记了 `GET /v1/get_union_vip`（`busi_type=concept`，登录，只读），**没有领取/升级端点**；`docs/kugou-api.md:120,125-128` 把 `t1`、`vip_token` 记为概念版会话字段。
- 已实现部分：`internal/kugou/client_vip.go:17` 定义 `vipBaseURL`；`:69-101` 的 `UnionVIP` 用 `GET /v1/get_union_vip?busi_type=concept`、`SignAndroid`、`ReadOnly:true`，要求 `token` + `userid`。
- 上游依据：以下路径与行号均相对上游仓库根目录，commit `795b67b`：
  - `module/youth_day_vip.js:1-12`
  - `module/youth_day_vip_upgrade.js:3-19`
  - `module/youth_vip.js:1-16`
  - `module/youth_month_vip_record.js:1-10`
  - `module/youth_union_vip.js:1-16`
  - `module/team_period_info.js:17-56`、`module/team_my_status.js:17-57`、`module/team_my_info.js:17-57`、`module/team_my.js:17-68`、`module/team_join.js:17-70`
  - 文档：上游 `docs/README.md:2549-2594`（领取/升级/记录/状态）、`:4072-4124`（组队领取）；`docs/ERRORCODES.md:205-223`（错误码）。
  - 请求管线：上游 `util/request.js:113-124`（默认参数）、`:165`（默认 `https://gateway.kugou.com`）；`util/config.json:10-11`（`liteAppid=3116`、`liteClientver=11440`）。
  - 路由映射：上游 `server.js:118-119` 把文件名下划线换成 `/`，所以 `youth_day_vip.js` → `/youth/day/vip`、`youth_day_vip_upgrade.js` → `/youth/day/vip/upgrade`、`youth_month_vip_record.js` → `/youth/month/vip/record`、`youth_union_vip.js` → `/youth/union/vip`。
- 只读实测：2026-12-11 用本机已登录会话，仅发送 3 个 **GET**（`get_union_vip`、`get_month_vip_record`、`get_period_info`），未发送任何 POST。临时探针文件已删除，仓库未留测试代码；响应只记录字段结构，`userid`/token 等已脱敏。

## 2. 端点与请求形态

### 2.1 领取一天 VIP（核心领取接口）

- 方法/地址：`POST https://gateway.kugou.com/youth/v1/recharge/receive_vip_listen_song`
- 签名：`android`（默认 lite `appid=3116`、`clientver=11440`）。
- Query：默认注入 `dfid/mid/uuid/appid/clientver/clienttime/token/userid`，再额外带：
  - `source_id=90139`（上游写死）
  - `receive_day=YYYY-MM-DD`（来自调用方参数）
- 头：上游额外设 `content-type: application/x-www-form-urlencoded`，但**没有设置 body**（`module/youth_day_vip.js:4-11`）。
- Cookie：会话 `token`、`userid`、`dfid` 等；上游模块里的内嵌自测 cookie 属于敏感数据，**不得照搬**。
- 上游文档说明：`/youth/day/vip` 领取“传入日期一天 VIP”，建议不要领太多天（`docs/README.md:2557-2569`）。
- 注意：上游 README 的 `/youth/vip` 并非领取接口，而是 `module/youth_vip.js` 的广告播放上报；先前的“领取 VIP”模块已被标注“目前不可使用”（`docs/README.md:2549-2555`）。

### 2.2 升级概念版 VIP（畅听）

- 方法/地址：`POST https://gateway.kugou.com/youth/v1/listen_song/upgrade_vip_reward`
- Query：`kugouid=<当前 userid>`（数字）、`ad_type=1`，其余同上默认参数。
- 无自定义 body/头（`module/youth_day_vip_upgrade.js:3-19`）。
- 前置：上游 README 明确“需要先领取一天 VIP（`/youth/day/vip`）”（`docs/README.md:2571-2578`）。

### 2.3 广告播放上报（不是领取）

- 方法/地址：`POST https://gateway.kugou.com/youth/v1/ad/play_report`
- Body：`{ad_id: 12307537187, play_end: <毫秒>, play_start: <毫秒-30000>}`（`module/youth_vip.js:1-16`）。
- 语义：上报看过 30 秒广告，服务于任务条件；上游 README 标注该接口“目前不可使用”（`docs/README.md:2549-2555`）。

### 2.4 只读：当月领取记录

- `GET https://gateway.kugou.com/youth/v1/activity/get_month_vip_record?latest_limit=100`（`module/youth_month_vip_record.js:1-10`）。
- 实测响应 `data` 键：`month`、`server_time`、`list`、`sign_list`、`future_duration`。
- `list[]` 项：`{day, receive_vip, recharge_num, vip_type}`；`future_duration` 含 `download_duration`、`download_receive_day`、`duration`、`future_received_today`、`month_num`、`seconds`、`up_seconds`。这些字段的业务含义尚未固化，不能据此推断“还能领几天”。

### 2.5 只读：已领取状态

- 上游 `module/youth_union_vip.js:1-16` 走 `GET https://kugouvip.kugou.com/v1/get_union_vip`，参数为 `busi_type=concept&opt_product_types=dvip,qvip&product_type=svip`。
- 上游 `module/user_vip_detail.js` 则只传 `busi_type=concept`；kgo-tui 现有实现属于后者。两者都是只读。

### 2.6 组队领取 VIP（活动制，v1 不做）

- 只读：`GET /youth/v1/ut/get_period_info`、`GET /youth/v1/ut/get_user_status?period_id=<id>`、`GET /youth/v1/ut/get_my_team_info?period_id=<id>`。
- 写入：`POST /youth/v1/ut/create_team`（body `{period_id}`）、`POST /youth/v1/ut/join_team`（body `{team_code}`）。
- 特殊协议：这些模块把原始 token 变成 `'h5' + uppercase(hex(RSA_NO_PADDING(prefix + token)))`，并用带请求体的 web 签名；与普通 android 签名不同（`module/team_join.js:36-70`、`module/team_my.js:36-68`）。
- 实测：`get_period_info` 用普通 android 签名也返回 `status=1`，但**不能据此认为写接口也接受**，故不推广。

## 3. 前置条件、幂等与副作用

### 3.1 登录与设备

- 所有领取/升级/记录接口都要求已登录：`token` + `userid`，并带 `dfid`/`mid` 设备态（`util/request.js:113-124`）。
- **`t1` / `vip_token` 不是上游领取/升级模块的入参**：`youth_day_vip.js`、`youth_day_vip_upgrade.js` 均未读取它们。本机 `session.json` 当前只有 `token`、`user_id` 等，没有 `t1`/`vip_token`，只读请求仍成功。  
  → 结论：只读**不需要** `t1`/`vip_token`；领取是否在服务端额外校验它们**无法在不领取的前提下验证**，标“待验证”。

### 3.2 时间与任务条件

- `receive_day` 必须 **>= 当天**：错误码 `304003`“日期不得小于今日”（`docs/ERRORCODES.md:220`）。
- 领取是**活动/任务制**，不是无条件的每日签到：
  - 接口名 `receive_vip_listen_song`（听歌领取）、`source_id=90139` 固定活动来源；
  - 另有 30 秒广告播放上报（`/youth/v1/ad/play_report`）；
  - 上游 README 描述“每天可领取 1 天 VIP 时长，需要领取 8 次，每次增加 3 小时”（`docs/README.md:2551`），与“领一天”接口的“一天”口径存在冲突，说明活动规则随版本/入口变化。
- 升级接口依赖“先领取一天 VIP”（`docs/README.md:2571-2574`），`ad_type=1` 固定。
- 组队活动有明确期次：只读实测当前 `current_period_info = {id:314, name:"第158期", start_time:"2026-12-09 00:00:00", end_time:"2026-12-15 23:59:59", status:0, status_name:"进行中"}`，上一期 `status=2` 已结束；写入受期次、队伍状态约束（`143003/143004/143013`，`docs/ERRORCODES.md:221-223`）。

### 3.3 幂等性

- 上游错误码提供了“已领取/无需升级”的语义：
  - `131001` 今日 VIP 已领取；
  - `297000` 无需升级（svip 仍在有效期）；
  - `297002` 已升级 SVIP（`docs/ERRORCODES.md:210-212`）。
- 但**没有幂等键**，也没有“重复调用绝对安全”的协议保证；只能靠错误码事后判断。对写操作应做到 **at-most-once**：按钮置灰、单次请求、失败不自动重试。

### 3.4 副作用（会改账号状态）

- 领取一天：会延长/新增 `busi_vip` 中的 `svip`、`tvip` 行，改变 `vip_begin_time`/`vip_end_time`。
- 升级：会改变会员产品/有效期，可能把账号升为畅听/SVIP 形态。
- 组队创建/加入：会改变当期队伍成员关系。
- 因此它们**不属于可以后台批量执行的操作**；自动调用或“启动时顺手领一下”都是越权改变用户账号。

## 4. 只读实测（2026-12-11，脱敏）

### 4.1 `GET /v1/get_union_vip?busi_type=concept`

- HTTP 200，`status=1`、`error_code=0`。
- `data.busi_vip` 同时返回两条生效记录：
  - `product_type=svip`、`is_vip=1`、`is_paid_vip=0`、`vip_begin_time=2026-12-10 18:52:14`、`vip_end_time=2026-12-11 18:52:14`；
  - `product_type=tvip`、`is_vip=1`、`is_paid_vip=0`、同样的起止时间；
  - `userid`：已脱敏。
- 外层镜像字段 `is_vip=0`、`vip_type=0`，而 `busi_vip` 行为 `1`。这与 `client_vip.go:304-353` 的“先看产品行，再看顶层镜像”策略一致：**以 `busi_vip` 为准**，外层字段可能滞后。
- 起止时间恰好相差 1 天，形态与“领取一天”一致；但本次未领取，不对因果下结论。

### 4.2 `GET /youth/v1/activity/get_month_vip_record?latest_limit=100`

- HTTP 200，`status=1`。
- 返回结构见 §2.4；`list` 中历史记录项形如 `{day:"2026-09-09", receive_vip:1, recharge_num:1, vip_type:"svip"}`。

### 4.3 `GET /youth/v1/ut/get_period_info`

- HTTP 200，`status=1`，当期活动进行中（见 §3.2）。

> 以上均为 GET，只读取状态；没有触发任何领取或升级。

## 5. 实现建议

### 5.1 现在就能安全做

1. 保持 `UnionVIP` 只读展示，并在 UI 区分“未登录 / 非会员 / svip / tvip / 到期时间”。
2. 可选：新增 `get_month_vip_record` 只读展示“本月已领日期”，用于解释为什么今天不能再领；短时缓存，失败不影响主流程。
3. 领取/升级入口不要隐藏事实：明确写“请在酷狗概念版 App 内领取/升级”，不要放假按钮、不要伪造成功。

### 5.2 不建议做（领取/升级/组队写入）

- 端点可验证，但**不适合自动实现**：活动任务制、规则随版本变化、会改账号状态、上游自标测试接口、无幂等键。
- 组队写入还需要额外实现活动专属的 `h5` RSA 无填充 token 与带 body 的 web 签名，成本与风险都高于收益。

### 5.3 若 phase 2 一定要实现领取/升级，前置条件

1. 仅由用户在设置/会员页**显式点击**触发，弹确认框写清 `receive_day` 与“会改变账号会员状态”。
2. 已登录 + 有效 `dfid`；日期用本地当天，校验 `receive_day >= today`。
3. 单次请求、按钮置灰、**不自动重试**、不做启动时自动领取；本地按天去重。
4. 解析并区分：`131001` 今日已领、`297000/297002` 无需升级、`304003` 日期非法、`20006` 签名、`20010/20002` 参数、`20017/20018` 登录失效、`143xxx` 活动/队伍。
5. 成功后**重新读** `get_union_vip` 展示结果，不假设成功、不本地改会员状态。
6. 默认关闭的功能开关，端点失效时可快速下线；文档标“测试接口，随时可能变化”。
7. 若要组队：先实现 `h5` token 与专属签名，并只做“查询期次/我的状态”，创建/加入仍应引导 App。

## 6. 待验证

- 领取接口实际是否需要请求 body；上游只设了 `content-type` 头但未发 body。
- 领取/升级是否在服务端额外校验 `t1`/`vip_token`（上游模块不传，无法在不领取的情况下验证）。
- `ad/play_report` 是否是 `receive_vip_listen_song` 的硬前置，还是两条独立任务。
- `source_id=90139` 是否长期固定，活动换期后是否变化。
- `future_duration` 各字段语义（尤其 `download_receive_day`、`duration`）。
- 重复领取除 `131001` 外是否绝对幂等。
- 升级后具体改变哪个产品（tvip/svip）与有效期，`ad_type=1` 是否固定。
- 组队接口的 `h5` token 前缀/公钥是否与当前 lite 版本一致；普通 android 签名对写接口是否可用（未验证）。

## 7. 依据索引

| 结论 | 依据 |
|---|---|
| 现有只读 VIP 已实现 | `internal/kugou/client_vip.go:17,69-101,304-353`；`docs/kugou-api.md:173` |
| 领取一天端点与参数 | 上游 `module/youth_day_vip.js:1-12`；`docs/README.md:2557-2569` |
| 升级端点与前置 | 上游 `module/youth_day_vip_upgrade.js:3-19`；`docs/README.md:2571-2578` |
| `/youth/vip` 实为广告上报且不可用 | 上游 `module/youth_vip.js:1-16`；`docs/README.md:2549-2555` |
| 当月记录只读 | 上游 `module/youth_month_vip_record.js:1-10`；`docs/README.md:2580-2586` |
| 会员状态只读两种参数 | 上游 `module/youth_union_vip.js:1-16`、`module/user_vip_detail.js:1-10` |
| 组队端点与特殊签名 | 上游 `module/team_period_info.js:17-56`、`team_my_status.js:17-57`、`team_my_info.js:17-57`、`team_my.js:17-68`、`team_join.js:17-70`；`docs/README.md:4072-4124` |
| 错误码/幂等语义 | 上游 `docs/ERRORCODES.md:205-223` |
| 默认参数与 lite 身份 | 上游 `util/request.js:113-124,165`；`util/config.json:10-11` |
| 路由映射 | 上游 `server.js:118-119` |