-- Auth Service MySQL Schema

CREATE TABLE IF NOT EXISTS users (
    id VARCHAR(64) PRIMARY KEY,
    -- tenant_id：行级租户归属（D4 / issue #27 裁决②）。
    -- 归属随创建写入，之后不可改挂（UpdateUser 不设该列）。
    tenant_id VARCHAR(64) NOT NULL DEFAULT '',
    username VARCHAR(128) NOT NULL UNIQUE,
    email VARCHAR(256) NOT NULL,
    password_hash VARCHAR(256) NOT NULL,
    status VARCHAR(32) NOT NULL DEFAULT 'active',
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    must_change_password TINYINT(1) NOT NULL DEFAULT 0,
    -- 2FA/TOTP（B1）：三列全部 NOT NULL DEFAULT，既有库由 ensureColumn 幂等补列。
    -- secret 与 password_hash 同性质（泄露即可离线算码），存储侧只存 base32 密钥本体，
    -- 响应永不回传；totp_pending_secret 是 enroll→activate 两步绑定的暂存位。
    totp_secret VARCHAR(64) NOT NULL DEFAULT '',
    totp_pending_secret VARCHAR(64) NOT NULL DEFAULT '',
    totp_enabled TINYINT(1) NOT NULL DEFAULT 0,
    INDEX idx_users_username (username),
    INDEX idx_users_tenant (tenant_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE IF NOT EXISTS roles (
    id VARCHAR(64) PRIMARY KEY,
    name VARCHAR(128) NOT NULL UNIQUE,
    description VARCHAR(512) DEFAULT '',
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    INDEX idx_roles_name (name)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE IF NOT EXISTS permissions (
    id VARCHAR(64) PRIMARY KEY,
    name VARCHAR(128) NOT NULL UNIQUE,
    description VARCHAR(512) DEFAULT '',
    perm_group VARCHAR(128) DEFAULT ''
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE IF NOT EXISTS user_roles (
    user_id VARCHAR(64) NOT NULL,
    role_id VARCHAR(64) NOT NULL,
    PRIMARY KEY (user_id, role_id),
    FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE,
    FOREIGN KEY (role_id) REFERENCES roles(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE IF NOT EXISTS role_permissions (
    role_id VARCHAR(64) NOT NULL,
    permission_name VARCHAR(128) NOT NULL,
    PRIMARY KEY (role_id, permission_name),
    FOREIGN KEY (role_id) REFERENCES roles(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE IF NOT EXISTS refresh_tokens (
    token_hash VARCHAR(256) PRIMARY KEY,
    user_id VARCHAR(64) NOT NULL,
    tenant_id VARCHAR(64) DEFAULT '',
    device_fp VARCHAR(256) DEFAULT '',
    expires_at TIMESTAMP NOT NULL,
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE,
    INDEX idx_refresh_tokens_user (user_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE IF NOT EXISTS jti_blacklist (
    jti VARCHAR(64) PRIMARY KEY,
    expires_at TIMESTAMP NOT NULL,
    INDEX idx_jti_blacklist_expires (expires_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

-- 2FA 登录挑战（B1）：一次性短 TTL（≤120s）令牌的服务端记录。
-- 存储侧只存 SHA-256 哈希（token 明文只在登录响应出现一次）；单次有效 =
-- 消费即删（ConsumeTOTPChallenge 在事务里 SELECT ... FOR UPDATE + DELETE）。
CREATE TABLE IF NOT EXISTS totp_challenges (
    token_hash VARCHAR(256) PRIMARY KEY,
    user_id VARCHAR(64) NOT NULL,
    expires_at TIMESTAMP NOT NULL,
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE,
    INDEX idx_totp_challenges_expires (expires_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
