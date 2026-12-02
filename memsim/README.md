# memsim — Redis 键值存储内存占用推演工具

针对一次真实事故的容量工具：业务把用户画像大哈希拆成大量小哈希、给
有序集合成员加长前缀，部分键刚好越过 listpack/intset 的紧凑存储线，
整体编码切换成普通结构，内存翻倍；而编码切换是**单向**的，删字段不会
自动退回紧凑结构。本工具用 Go 仿真 Redis 7.2 的内存布局，回答四个问题：

1. 五种类型在不同成员数/成员长度下的**实际单键字节数**（含分配器档位取整）；
2. 从抽样导出推算整体内存，找出**刚过线/临界**的键，量化调阈值与拆键的
   节省量和操作代价；
3. 回放写入/删除，**复现编码只升不降**，给出需要重写的键清单与回收量；
4. intset 宽度、共享整数、TTL 开销等细节全部计费，并说明与真实值的偏差来源。

## 快速开始

```bash
go build ./...

# 1. 造数据（默认千万键，2% 抽样，全量 gzip 流式落盘）
go run ./cmd/memsim generate -keys 10000000 \
    -out data/sample10m.jsonl -full data/full10m.jsonl.gz

# 2. 单键字节表（每种类型 × 每种编码 × 成员数/长度网格）
go run ./cmd/memsim table

# 3. 抽样分析：编码分布、过线清单、阈值/拆键方案
go run ./cmd/memsim analyze -in data/sample10m.jsonl -report data/analyze.json

# 4. 单向编码仿真（扩容过线 → 删回线内 → 重写回收）
go run ./cmd/memsim simulate -keys 2000

# 5. 验收：分析式估算 vs 逐块分配仿真（误差须 ≤2%），并对比粗算
go run ./cmd/memsim verify -full data/full10m.jsonl.gz -sample data/sample10m.jsonl

# 6. 仪表盘
go run ./cmd/memsim serve -report data/analyze.json
# 浏览器打开 http://localhost:8080
```

## 架构

```
internal/
  model/    静态布局常量与单键分析式估算（无状态，O(1)/键）
            alloc.go jemalloc 档位 · sds.go · listpack.go · intset.go
            dict.go · string.go · hash.go · set.go · zset.go · list.go
  gen/      确定性合成数据（PCG 随机种子，可复现），流式 JSONL
  analyze/  抽样加载、过线分类、阈值网格扫描、拆键推演
  sim/      有状态仿真：编码单向升级、intset 宽度、重写回收
            footprint.go 是与 model 独立的第二条核算路径（逐块分配）
  web/      单文件仪表盘（内嵌，无外部依赖）
cmd/memsim  CLI：generate/analyze/simulate/verify/table/serve
```

**两条独立核算路径**是验收可信度的关键：`model.SizeKey` 用结构体尺寸
公式直接算；`sim.FootprintKey` 模拟每次 malloc 逐块累计。两者在同一全量
数据上必须 ≤2% 吻合，否则说明布局常量有误。

## 验收口径

`verify` 输出三个总量：

| 总量 | 含义 |
|---|---|
| analytical | 分析式估算，含 jemalloc 取整、主 dict 桶数组、TTL dict |
| simulator | 逐块分配仿真，独立代码路径，同时给出取整 slack 占比 |
| naive | 键名+成员+值的裸长度求和（运维常用的粗算） |

实测千万键规模（`make verify`，流式、峰值内存 ~32MB）：

| 指标 | 实测值 |
|---|---|
| 分析式 vs 逐块仿真总误差 | **0.0001%**（每种类型均 0.000x%，远低于 2% 验收线） |
| 抽样推算 vs 全量真值（2% 抽样率） | 0.23%（统计误差，非模型误差） |
| 真实 / 粗算倍数 | **2.23x**，即长度粗算低估约 55% |
| jemalloc 档位取整 slack 占比 | 约 11.9% |
| 10M 全量验收耗时 / 峰值内存 | ~15 分钟 / 32 MB（gzip 流式解压） |

## 与真实 Redis 的偏差

见 [docs/accuracy.md](docs/accuracy.md)，按影响排序列出了固定前提
（分配器版本、rehash 状态、跳表层高随机性、listpack/SDS 预分配 spare、
quicklist 压缩等）以及逐项源码对照清单。

## 数据特征（生成器覆盖事故场景）

- 大量小哈希（画像分片），约两成键被刻意放在 512 条目线/64 字节值线 ±10%；
- 有序集合成员带 ~50 字节长前缀，集中在 128 条目线附近；
- 纯数字集合，int16/int32/int64 三种宽度混合，聚集在 512 intset 线；
- 约 60% 的键带 TTL（10 分钟–30 天），与无 TTL 键混合；
- quicklist 列表与整数/embstr/raw 三态字符串。
