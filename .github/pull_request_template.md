## 变更说明

<!-- 简要说明这次改了什么、为什么改 -->

## 变更类型

- [ ] 新功能
- [ ] 修复
- [ ] 性能优化
- [ ] 重构 / 工程化
- [ ] 文档

## 测试

- [ ] `make lint` 通过（gofmt、go vet、Python 语法）
- [ ] `make test-all` 通过（`go test`、`go test -race`、`go vet`）
- [ ] `make bench-text` 通过（文本质量 CER 回归）
- [ ] 新增或修改的行为有对应的单元 / 集成 / 接口 / 安全测试
- [ ] 涉及性能的改动附上前后对比数据（耗时、RTF、内存）

## 文档（代码变更时必填）

- [ ] 已更新 `CHANGELOG.md`
- [ ] 已更新 `README.md` 或 `docs/`（架构、配置、指标、兜底策略有变化时必须更新 `docs/ARCHITECTURE_AND_BENCHMARKS.md`）
- [ ] 仅文档或配置注释变更，无需其他文档

## 安全

- [ ] 没有提交 `.env`、`var/`、`dist/` 或任何密钥、Webhook、令牌
- [ ] 新增日志或状态输出不会泄露密钥（经过脱敏）
