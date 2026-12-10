# Phase 2 协议实网冒烟报告

- 日期：2026-12-10
- 环境：本机 XDG 会话（`~/.config/kgo-tui`），真实登录态；dfid 已注册
- 方式：临时 Go 探针直接调用 `internal/kugou`，只用 GET / 只读 POST；不调用上报、收藏、加歌、删除等写接口
- 脱敏：只记录布尔、条数、字段名与掩码；不含 token/cookie/URL 查询串/完整地址
- 结论：**phase 2 的 7 组端点全部可通**。其中 6 处真实字段/参数映射错误已修复并补单测，1 处结论改写（`/v6/priv_url` 音频加密）。

## 汇总

| # | 端点组 | 结果 | 条数/形态 | 备注 |
|---|---|---|---|---|
| 1 | 私人 FM（4 频道） | 通过 | 各 5 首 | 游标字段正确；连续两次无重复 |
| 2 | 探索发现 | 通过 | 13 张卡片（8 有歌 / 1 有标签 / 4 空） | 卡片批量 3 轮，约 2.8s |
| 2b | 歌单分类 + 分类歌单 | 通过 | 90 个叶子分类；30 首/页 | 需用叶子 id，父 id 返回空 |
| 3 | 榜单 / 详情 / 歌曲 | 通过 | 55 个榜单；30 首/页 | 曲目数在 `extra.resp.all_total` |
| 4 | 歌手 / 专辑 | 通过 | 详情 + 30 单曲 + 30 专辑 + 13 曲 | 免登录可用 |
| 5 | 搜索增强 | 通过 | 建议 30 / 热搜 9 组 262 词 / 专辑 20 / 歌手 30 | 综合搜索 12 个分区 |
| 6 | 音质 | 部分通过 | 128/320/FLAC 明文可取；Hi-Res 见下 | `priv_url` 全部返回加密条目 |
| 7 | 歌单（只读） | 通过 | 4 个歌单；自建 215/174 首；收藏 566 首 | 收藏需走公开接口 |

## 1. 私人 FM

`PersonalFM` 四个频道 `normal` / `small` / `peak` / `radio` 均返回 5 首。

- 每首 `hash`、`title`、`artists`、`audio_id`、`mix_id`、`duration` 均映射成功。
- 游标：`cur_mark` 有值（8 字符）；`mark_list` 为空串（服务端本批就返回空，不是解析失败）；`sync_point=0`；`song_pool_id=0`。
- 连续两次：首次 `action=login`，第二次 `action=play` 带上一首 hash + `remain_songcnt`，两批 5 首与首批**零重复**。
- 未调用 `click_red` / `garbage`。

修复：FM 歌曲行此前读不到封面（服务端只在 `trans_param.union_cover` 给封面，且 `album_name` 常为空）。已把 `union_cover` 纳入封面回落链。

## 2. 探索发现

`DiscoveryCards` 共 13 张卡片，耗时约 2.8s：

- 有歌：3001 / 3004 / 3005 / 3006 / 3014 / 3032 / 3101 / 3102（10~30 首/张）
- 有标签：3103（3 个标签、18 首歌）
- 空：3104（频道）/ 3105（长音频）/ 3106（实验室）/ 3107（AI 免费听）

子接口直连 `DiscoveryCard` 对 3001 / 3103 / 3104 都成功。

`PlaylistTags`：实网是**两层结构**（6 个父分类 + 90 个叶子），`data` 本身是数组。用父分类 id 调 `CategoryPlaylists` 恒返回 0 条，必须用叶子 id（实测 587 / 660 / 1104 各 30 条/页）。

修复：

1. `PlaylistTags` 展平 `son[]`，父分类名写入 `Intro`（原实现只读顶层，只有 6 条且都不能用）。
2. 3107 卡片把歌放在 `data.list` 而非 `data.song_list`，原实现会判为空卡片；已加 `list` 回落。

## 3. 榜单

- `Charts`：55 个榜单，全部有 `rankid`/`rankname`/3 首预览。
- `ChartDetail`：元信息齐全（名称/简介/封面/更新频率）。
- `ChartSongs`：30 首/页，`total` 正常。

修复两处：

1. **曲目数**：实网 `song_total` 缺失，原实现回退 `play_times`（播放次数），导致界面显示「10708320 首」。改为读 `extra.resp.all_total`（实测 500）。
2. **时长**：`/openapi/kmr/v2/rank/audio` 只给 `duration_128/320/flac/high`，没有通用 `duration`/`timelength`，原实现 `Duration=0`。已加分档时长回落。

## 4. 歌手 / 专辑

用搜索命中的歌手（id 长度 4）验证：

- `ArtistDetail`：名称/头像/简介/专辑 49/单曲 1905/粉丝数齐全。
- `ArtistSongs`：`sort=hot` 与 `sort=new` 各 30 首。
- `ArtistAlbums`：30 张，全部有名称。
- `AlbumDetail`：名称/歌手/封面/发行日期/语言/热度齐全。
- `AlbumSongs`：13 首，`hasMore=false`（与 `total` 一致）。

无修复。

## 5. 搜索增强

| 端点 | 结果 |
|---|---|
| `SearchSuggest("晴天")` | 30 条建议；空词本地返回空且不发请求 |
| `HotSearches` | 9 组、262 个词，组名齐全 |
| `SearchAlbums` | 20 条，名称与歌手齐全 |
| `SearchArtists` | 30 条，名称齐全 |
| `ComplexSearch` | 12 个分区：song/mv/collect/program/album/author 有数据 |

`ComplexSearch` **不是** 20006 签名失败，实际 `status=1` 正常返回。分区类型原样保留（`othersearch`/`similar`/`applet`/`musicphoto`/`ksong`/`talent` 本批为空）。

无修复。

## 6. 音质

`SongURL`（`/v5/url`，明文链路）对榜单首曲：

| 档位 | 结果 | 格式 | 可达 |
|---|---|---|---|
| 128 | 成功 | mp3 | 206 + `audio/mpeg` |
| 320 | 成功 | mp3 | 206 + `audio/mpeg` |
| FLAC | 成功 | flac | 206 + `audio/x-flac` |
| Hi-Res(`high`) | 拒绝降级 | 服务端回 mp3 | — |

Hi-Res 用另一首带 `hash_high` 的曲目复测：`SongURL(high)` 成功返回 flac（65MB，可达）。所以 **Hi-Res 明文链路可用**，但只对真有该档资源的曲目成立；无该档时协议层拒绝静默降级，符合设计。

`PrivURL`（`/v6/priv_url`）结论（8 首样本，每首 4 档）：

- 明文条目 **0**，加密条目 **100%**（`mgg` / `mflac`，`en_ekey` 960 字符）。
- 可播条目的 `_msg` 都是 `Allow: the audio is free(copyright)`，`fail_process=0`、`pay_type=0`。
- 因此 `/v6/priv_url` 目前**只能用来查档位可用性**，不能取到可播放明文；播放仍应走 `/v5/url`。

修复三处：

1. **`resource.album_audio_id` 必须是字符串**。发数字会稳定返回 `status=0, error_code=20010`，与「未登录」完全同码，极易误判。这是本次最有价值的发现（原实现发数字，`PrivURL` 100% 失败）。
2. **`qualities[]` 数组只回第一条且 `high` 会漂移**：请求 `[high,flac,320,128]` 返回 `flac`，请求 `[128,320]` 返回 `128`。单值 `quality` 字段才稳定。改为每档一次请求、按 quality 去重合并。
3. **`privilege>0` 不是付费标志**：可播条目 `privilege` 常为 8/10，原实现据此判 `Paid=true` 会把所有歌标成 VIP。改为按 `fail_process != 0 || pay_type > 0` 判定。

## 7. 歌单（只读）

- `Playlists`：4 个（默认收藏 0 首 / 我喜欢 215 / 收藏他人 566 / 自建 174），`listid` 与 `global_collection_id` 都有。
- `PlaylistDetails`：批量 3 个 id，返回 3 条，名称齐全。
- `PlaylistSongs`：自建 215 首一次读完；收藏的 566 首**分页 30 首/页**（第 1/2/19 页分别 30/30/26）。

修复两处：

1. **`musiclib_id` 是数字 0 而非缺失**：原实现「非空即专辑」，把所有歌单都过滤掉，`PlaylistDetails` 恒返回 0 条。改为 `!= 0`。
2. **收藏歌单曲目读不出**：`/v4/get_list_all_file_v3` 对他人歌单恒返回空 `info`（`type=0/1` 都一样），必须用原始作者的 `list_create_gid` 走公开接口 `/v2/get_other_list_file_nofilt`（`begin_idx` 偏移，`x-router: pubsongs.kugou.com`）。已新增 `Playlist.CreatorGID` 字段与 `otherPlaylistSongs` 分支。

写接口（新建/收藏/删除/改名/加歌/删歌）按要求未实测。

## 待验证 / 未覆盖

- `3104` 频道卡片：子接口 `status=200` 且 `data.list` 有 9 个频道，但频道不是歌曲，当前映射按「空卡片」处理。是否要在 UI 展示频道入口，取决于 `ui-ux.md`，本次不改。
- `3105` 长音频 / `3106` 实验室：子接口正常但 `data.list` 为空（服务端按账号/场景不投放），不是解析问题。
- `PrivURL` 的 `high` 档在部分曲目只返回 `status=1` 但 `info` 无地址（`bitrate=0`、`filesize=0`）。语义待定，当前按 `ErrQualityUnavailable` 处理。
- `/v2/get_other_list_file_nofilt` 的 `type`/`mode` 取值组合只验证了 `type=1, mode=1`。
- 播放地址实际有效期未复测（仍按 `ct + 1h` 推断）。

## 验证

```
go test ./internal/kugou/...   ok
go test ./...                  ok（含 tui/player/desktop）
go vet ./...                   无输出
gofmt -l internal cmd/kgo-tui  无输出
```

新增/更新单测：

- `TestChartsSongCountFromExtra`、`TestChartSongsDurationFromPerQuality`
- `TestPlaylistTagsFlattensChildren`
- `TestDiscoveryCardSongsInList`
- `TestPlaylistDetailsKeepsMusicLibIDZero`
- `TestPlaylistSongsCollectedUsesCreatorGID`
- `TestPrivURLRequestFields`（改为逐档断言 + 字符串 id）、`TestPrivURLDefaultQualities`（改为逐档）、`TestPrivURLPrivilegeIsNotPaid`

新增 fixture：`chart_list_live.json`、`chart_songs_live.json`、`playlist_tags_tree.json`、`discovery_card_list.json`（全部为脱敏后的结构样本）。
