-- 003_devices_environment.sql：devices 表补 environment 列（授权设备数按环境分别计数）。
--
-- PG 迁移序号与 MySQL 轨独立；对应 MySQL 041。
--
-- 背景与口径同 MySQL 041：商业授权的设备数上限按"生产 N 台 + 灾备 M 台"两笔额度
-- 各自独立计算，灾备环境的已纳管设备不与生产合并。环境由控制面按 --environment
-- 打标，生产控制面与灾备控制面各打各的（即使共用同一个数据库也不互相计入）。
--
-- 兼容性：列可空且默认 ''，存量设备保持未标注；未标注设备按"属于本实例环境"
-- 保守计入（宁可早拦，不可少算）。

ALTER TABLE devices ADD COLUMN IF NOT EXISTS environment varchar(64) DEFAULT '';
