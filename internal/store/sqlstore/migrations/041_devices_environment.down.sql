-- 041_devices_environment.down.sql — 回滚 devices.environment 列（谨慎：会丢失环境标注）。
--
-- 回滚后所有设备回到"未标注"状态，计数按"属于每个实例的环境"保守计入：
-- 生产与灾备两侧的用量都会算进各自额度（可能提前触顶），但不会少算。
ALTER TABLE devices DROP COLUMN environment;
