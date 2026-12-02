# memsim 模型与真实 Redis 的偏差来源

本工具按 Redis 7.2（64 位、little-endian、jemalloc 5.3.0）的源码常量建模。
所有结构体尺寸、编码切换阈值、SDS/listpack/intset 布局均逐项对照过
`src/*.h`、`src/*.c`（见下表）。分析式估算与独立的逐块分配仿真在千万键
上的总误差目标 ≤2%，实测见 `verify` 输出。下面列出**模型与真实实例
仍可能存在偏差的地方**，按影响排序。

## 1. 建模时有意固定、生产中可能不同的前提

| 前提 | 模型取值 | 真实环境可能的差异 | 偏差方向 |
|---|---|---|---|
| 分配器 | jemalloc 5.3.0 档位表（Redis 自带版本） | libc malloc（`MALLOC=libc`）或 tcmalloc；不同 jemalloc 版本小类微调 | 档位取整部分不同，通常 <5% 的取整余量差 |
| 架构 | 64 位 LP64 | 32 位实例结构体更小 | 不适用（现网均 64 位） |
| dict 状态 | 稳定态单哈希表，rehashidx=-1 | rehash 进行中时两张表并存，桶数组临时翻倍 | 短时高估不到 1%，rehash 结束消失 |
| dict 扩容时机 | used/size 到 1.0 即扩到下一 2 次幂 | `dict_resize_avoid`（持久化期间）要到 5 倍才强制扩 | 模型可能**低估**持久化期间的桶占用 |
| 跳表节点层高 | 期望值（p=1/4 几何分布，E[level]=4/3） | 单实例是一次随机实现 | 均值无偏；单键波动 ±1 层 = ±16B/节点，总量收敛 |
| listpack 预分配 | 按最终内容精确计费（无 spare） | 追加写入时 `lpPrealloc` 会留 spare，未 shrink 前偏大 | 模型对"频繁 append 后未重写"的键**低估** |
| SDS 预分配 | 新建按精确长度计费，不模拟历史 spare | append 型字符串经 `_sdsMakeRoomRequest` 带 spare（倍增至 1MiB 后改 +1MiB） | 同上；增长策略常量已在 `sds.go` 留档但未接入主计费 |
| quicklist 压缩 | 关闭（`list-compress-depth 0`） | 开启深度压缩后中间节点 LZF 变小 | 模型**高估**开压缩的 list |
| quicklist 超大元素 | 元素编码后 >8KiB 时建 PLAIN 节点（裸 SDS 无 listpack 帧），见 `PlanListNodes` | 与 Redis `quicklistNodeExceedsLimit` 一致 | 一致；合成数据最大元素 ~216B，不触发该路径 |
| keyspace dict 元数据 | 按两个 dict（db->dict、db->expires）的结构体+桶数组 | 实际还有 `dictType` 静态结构（不占实例堆）、cluster 元数据 | 静态部分不计是对的；cluster 元数据未建模 |

## 2. 已精确建模、容易被其他估算工具漏掉的细节

这些不是偏差，是本工具相对"长度相加粗算"多出来的部分（实测粗算低估约 55%）：

- **jemalloc 档位取整**：24B 的 dictEntry 实际占 32B；任何请求都向上对齐到
  size class。实测取整 slack 占总量约 12%。
- **整数集合 intset**：2/4/8 字节三档宽度，8 字节定长头；升级单向，删宽值
  不会自动降档（仿真器复现）。
- **共享整数对象**：0–9999 的整数字符串值指向 `shared.integers`，**没有
  每键 robj 分配**；≥10000 的整数走独享 int 编码 robj。
- **embstr/raw 边界**：SDS payload ≤44 时 robj+SDS 一次连续分配（64B 档），
45 起拆成两个独立分配。
- **SDS 五档头**：1/3/5/9/17 字节，边界 31/255/65535/2^32；空串强制 type 8。
- **listpack 整数子编码**：0–127 占 2B（含 backlen）、13/16/24/32/64 位
  各档；字符串 6/12/32 位长度标记；backlen 在条目 >127B 时从 1B 变 5B。
- **过期开销**：TTL 键在 db->expires 多一个 24B（实占 32B）dictEntry，
  键指针与主 dict 共享不重复计费；expires dict 的桶数组按 TTL 键数单独建模。
- **跳表双份 SDS**：zset 转 skiplist 后每个成员在 dict 和 zslNode 各有一份
  SDS；zsl 头节点固定 32 层（32+31×16=528B 请求）。
- **set 的 keys_are_odd 优化未计入**：Redis 7.2 对全奇数指针集合有免
  dictEntry 优化，但该路径要求 key 为 SDS（偶对齐），实际生产集合几乎
  触发不到；保持保守按 24B/成员计。

## 3. 抽样推算误差（与模型误差区分）

`verify` 输出里有两个不同的误差：

1. **模型误差**：同一份全量数据，分析式合计 vs 逐块仿真合计。这是布局
   常量正确性的检验，实测 0.001% 量级。
2. **抽样误差**：用 2% 样本的均值放大到全量，与全量真值之差。这是统计
   误差，随样本量按 1/√n 收敛，2% 抽样、两千万级键空间下实测 <2%。
   过线键这类稀有事件建议对疑似类型分层抽样或提高采样率。

## 4. 源码对照清单（Redis 7.2.0）

| 模型文件 | 对照源码 |
|---|---|
| `alloc.go` | deps/jemalloc 5.3.0 size classes；`zmalloc.c` |
| `sds.go` | `sds.h` sdshdr5/8/16/32/64；`sds.c` sdsReqType/_sdsMakeRoomRequest |
| `listpack.go` | `listpack.c` LP_ENCODING_*、lpEncodeIntegerGetType、lpStringToInt64 |
| `intset.go` | `intset.c` INTSET_ENC_*、intsetUpgradeAndAdd |
| `dict.go` | `dict.h` struct dict/dictEntry、DICT_HT_INITIAL_EXP；`dict.c` _dictNextExp |
| `string.go` | `object.c` createEmbeddedStringObject、OBJ_ENCODING_EMBSTR_SIZE_LIMIT=44、OBJ_SHARED_INTEGERS |
| `hash.go` | `t_hash.c` hashTypeConvert、server.hash_max_listpack_*（默认 512/64） |
| `set.go` | `t_set.c` setTypeConvert、set_max_intset/listpack_*（512/128/64） |
| `zset.go` | `t_zset.c` zsetConvertAndExpand、zslRandomLevel（p=1/4, max 32）；`t_zset.h` zset/zskiplistNode |
| `list.go` | `quicklist.c` quicklistNodeExceedsLimit、optimization_level（-2 → 8192）；`quicklist.h` 40B/32B 结构 |
