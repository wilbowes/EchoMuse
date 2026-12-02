BEGIN TRANSACTION;
CREATE TABLE device_boots (
        device_id     TEXT    NOT NULL REFERENCES devices(device_id),
        boot_id       TEXT    NOT NULL,
        first_seen    INTEGER NOT NULL,
        firmware_ver  TEXT,
        boot_reason   TEXT, prev_clean INTEGER,
        PRIMARY KEY (device_id, boot_id)
    );
CREATE TABLE device_logs (
        id         INTEGER PRIMARY KEY AUTOINCREMENT,
        device_id  TEXT    NOT NULL,
        ts         INTEGER NOT NULL,
        level      TEXT    NOT NULL,
        source     TEXT    NOT NULL,
        message    TEXT    NOT NULL,
        FOREIGN KEY (device_id) REFERENCES devices(device_id)
    );
CREATE TABLE device_metrics (
        device_id        TEXT    NOT NULL,
        hour_ts          INTEGER NOT NULL,
        samples          INTEGER NOT NULL DEFAULT 0,
        cpu_sum          REAL    NOT NULL DEFAULT 0,
        cpu_max          REAL    NOT NULL DEFAULT 0,
        mem_used_sum     REAL    NOT NULL DEFAULT 0,
        mem_total_mb     REAL,
        storage_used_mb  REAL,
        storage_total_mb REAL,
        rssi_sum         REAL    NOT NULL DEFAULT 0,
        rssi_samples     INTEGER NOT NULL DEFAULT 0,
        rssi_min         REAL, link_speed_last  INTEGER, link_speed_min   INTEGER, wifi_freq_last   INTEGER, wifi_bssid_last  TEXT, tx_bytes_sum     INTEGER NOT NULL DEFAULT 0, rx_bytes_sum     INTEGER NOT NULL DEFAULT 0, tx_errors_sum    INTEGER NOT NULL DEFAULT 0, tx_dropped_sum   INTEGER NOT NULL DEFAULT 0, rx_crc_sum       INTEGER NOT NULL DEFAULT 0, rtt_sum_ms          INTEGER NOT NULL DEFAULT 0, rtt_samples         INTEGER NOT NULL DEFAULT 0, rtt_min_ms          INTEGER, rtt_max_ms          INTEGER, rtt_excursions      INTEGER NOT NULL DEFAULT 0, rtt_excursions_idle INTEGER NOT NULL DEFAULT 0, rtt_samples_idle INTEGER NOT NULL DEFAULT 0, cpu_temp_sum     REAL    NOT NULL DEFAULT 0, cpu_temp_samples INTEGER NOT NULL DEFAULT 0, cpu_temp_max     REAL, max_temp_max     REAL, cores_online_last INTEGER, cores_online_min  INTEGER, cores_total       INTEGER, thermal_limit_min INTEGER, ble_restarts_last   INTEGER, ble_hci_errors_last INTEGER, tcp_down_segs_sum    INTEGER, tcp_down_retrans_sum INTEGER, tcp_up_segs_sum      INTEGER, tcp_up_retrans_sum   INTEGER, tcp_rto_max_ms       INTEGER,
        PRIMARY KEY (device_id, hour_ts)
    );
CREATE TABLE device_wear (
        device_id     TEXT    NOT NULL REFERENCES devices(device_id),
        day           TEXT    NOT NULL,
        updated_at    INTEGER NOT NULL,
        emmc_rev      INTEGER,
        emmc_pre_eol  INTEGER,
        emmc_life_a   INTEGER,
        emmc_life_b   INTEGER,
        emmc_name     TEXT,
        emmc_date     TEXT,
        emmc_manfid   TEXT,
        PRIMARY KEY (device_id, day)
    );
CREATE TABLE devices (
        device_id         TEXT    PRIMARY KEY,
        label             TEXT,
        approved          INTEGER NOT NULL DEFAULT 0,
        ip                TEXT,
        firmware_ver      TEXT,
        firmware_previous TEXT,
        first_seen        INTEGER,
        last_seen         INTEGER,
        config            TEXT    NOT NULL DEFAULT '{}'
    , esphome_api_port INTEGER, esphome_noise_psk TEXT, use_global_config INTEGER NOT NULL DEFAULT 1, ble_proxy_port INTEGER, token TEXT, config_sections TEXT NOT NULL DEFAULT '[]', esphome_mac TEXT, base_os TEXT, kernel_arch TEXT, kernel_release TEXT, token_confirmed_at INTEGER, emos_version TEXT, emos_build TEXT, ble_proxy_key TEXT);
INSERT INTO "devices" VALUES('fixture-echo','Fixture',1,'192.0.2.20','v0.0.0',NULL,1796125719,1796125719,'{"owwOnDevice": "on", "wakeSound": false, "wakeSoundLevel": "medium", "volumeButtonSound": true, "wakeClipCapture": false, "wakeClipMinScore": 0.2, "wakeClipKeep": 50, "adcDigitalGain": 88, "adcMicpga": 40, "micGainDb": 24, "aecEnabled": true, "aecDelayMs": 0, "aecTailMs": 300, "aecRefSource": "auto", "startupVolume": 85, "vadThreshold": 0.001, "vadSpeechMs": 32, "vadSilenceMs": 900, "buttonSingleTapEvent": false, "buttonMultiTapMs": 0, "owwThreshold": 0.5, "bargeInEnabled": true, "bargeInThreshold": 0.25, "duckDb": -18.0, "responseLevel": "low", "streamReply": false, "owwModel": "hey_jarvis_v0.1", "wakeArbitrationMs": 700, "owwSpeexNs": false, "nsAsr": false, "saveUtterances": false, "bleProxyEnabled": false, "bleProxyConnections": false, "sendspinEnabled": false, "sendspinUnpaired": false, "beamformingEnabled": true, "beamAngle": -1, "wakeMic": 0, "eqBands": [0.0, 0.0, 0.0, 0.0, 0.0, 0.0, 0.0, 0.0], "eqLoudness": false, "bassGuardEnabled": true, "bassGuardDb": -30.0, "limiterEnabled": true, "limiterThreshold": -1.0, "limiterRelease": 150, "ledScene": "standard", "ledListenColor": "#00b400", "ledThinkColor": "#00c800", "remoteVolumeArc": false, "meterAttack": 0.6, "meterDecay": 0.3, "meterFloor": 0.06, "meterGamma": 2.2, "meterRef": 0.22, "meterCurve": 0.7, "agcEnabled": true, "consolePassword": "", "consoleTimeoutMin": 0, "sshEnabled": false, "sshAuthorizedKeys": "", "controllerEndpoints": []}',NULL,NULL,1,NULL,NULL,'[]',NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL);
CREATE TABLE sessions (
        token      TEXT    PRIMARY KEY,
        user_id    INTEGER NOT NULL,
        created_at INTEGER NOT NULL,
        expires_at INTEGER NOT NULL,
        FOREIGN KEY (user_id) REFERENCES users(id)
    );
CREATE TABLE system_config (
        key   TEXT PRIMARY KEY,
        value TEXT
    );
INSERT INTO "system_config" VALUES('schema_version','34');
INSERT INTO "system_config" VALUES('device_approval','strict');
INSERT INTO "system_config" VALUES('session_expiry_days','30');
INSERT INTO "system_config" VALUES('update_check_interval','3600');
INSERT INTO "system_config" VALUES('github_repo','wilbowes/EchoMuse');
INSERT INTO "system_config" VALUES('latest_version',NULL);
INSERT INTO "system_config" VALUES('latest_binary_url',NULL);
INSERT INTO "system_config" VALUES('last_update_check',NULL);
INSERT INTO "system_config" VALUES('next_esphome_port','16001');
INSERT INTO "system_config" VALUES('global_device_config','{"owwOnDevice": "on", "wakeSound": false, "wakeSoundLevel": "medium", "volumeButtonSound": true, "wakeClipCapture": false, "wakeClipMinScore": 0.2, "wakeClipKeep": 50, "adcDigitalGain": 88, "adcMicpga": 40, "micGainDb": 24, "aecEnabled": true, "aecDelayMs": 0, "aecTailMs": 300, "aecRefSource": "auto", "startupVolume": 85, "vadThreshold": 0.001, "vadSpeechMs": 32, "vadSilenceMs": 900, "buttonSingleTapEvent": false, "buttonMultiTapMs": 0, "owwThreshold": 0.5, "bargeInEnabled": true, "bargeInThreshold": 0.25, "duckDb": -18.0, "responseLevel": "low", "streamReply": false, "owwModel": "hey_jarvis_v0.1", "wakeArbitrationMs": 700, "owwSpeexNs": false, "nsAsr": false, "saveUtterances": false, "bleProxyEnabled": false, "bleProxyConnections": false, "sendspinEnabled": false, "sendspinUnpaired": false, "beamformingEnabled": true, "beamAngle": -1, "wakeMic": 0, "eqBands": [0.0, 0.0, 0.0, 0.0, 0.0, 0.0, 0.0, 0.0], "eqLoudness": false, "bassGuardEnabled": true, "bassGuardDb": -30.0, "limiterEnabled": true, "limiterThreshold": -1.0, "limiterRelease": 150, "ledScene": "standard", "ledListenColor": "#00b400", "ledThinkColor": "#00c800", "remoteVolumeArc": false, "meterAttack": 0.6, "meterDecay": 0.3, "meterFloor": 0.06, "meterGamma": 2.2, "meterRef": 0.22, "meterCurve": 0.7, "agcEnabled": true, "consolePassword": "", "consoleTimeoutMin": 0, "sshEnabled": false, "sshAuthorizedKeys": "", "controllerEndpoints": []}');
CREATE TABLE turns (
        id               INTEGER PRIMARY KEY AUTOINCREMENT,
        device_id        TEXT    NOT NULL,
        ts               REAL    NOT NULL,
        trigger_type     TEXT,
        wake_model       TEXT,
        wake_score       REAL,
        wake_threshold   REAL,
        noise_floor      REAL,
        outcome          TEXT,
        stt_text         TEXT,
        total_ms         INTEGER,
        vad_end_ms       INTEGER,
        stt_ms           INTEGER,
        tts_url_ms       INTEGER,
        tts_fetch_ms     INTEGER,
        playback_ms      INTEGER,
        audio_ms         INTEGER,
        tts_bytes        INTEGER,
        underruns        INTEGER,
        playback_periods INTEGER
    , min_depth     INTEGER, prime_wait_ms INTEGER, recv_span_ms  INTEGER, max_gap_ms    INTEGER, bytes_recv    INTEGER, send_ms       INTEGER, delivery_ms   INTEGER, eq_ms         INTEGER, audio_file TEXT, dev_wake_score REAL, dev_wake_delta_ms INTEGER, dev_shadow INTEGER, dev_threshold REAL, ctrl_wake_score REAL, ctrl_wake_delta_ms INTEGER, vad_start_ms INTEGER);
CREATE TABLE users (
        id            INTEGER PRIMARY KEY AUTOINCREMENT,
        username      TEXT    UNIQUE NOT NULL,
        password_hash TEXT    NOT NULL,
        role          TEXT    NOT NULL DEFAULT 'readonly',
        created_at    INTEGER NOT NULL
    , ha_user_id TEXT, oidc_issuer TEXT, oidc_subject TEXT);
CREATE TABLE wake_counters (
        device_id     TEXT    NOT NULL,
        hour_ts       INTEGER NOT NULL,
        near_misses   INTEGER NOT NULL DEFAULT 0,
        near_miss_max REAL    NOT NULL DEFAULT 0,
        underruns     INTEGER NOT NULL DEFAULT 0, dev_frames    INTEGER NOT NULL DEFAULT 0, dev_drops     INTEGER NOT NULL DEFAULT 0, dev_crossings INTEGER NOT NULL DEFAULT 0, dev_max_score REAL    NOT NULL DEFAULT 0, dev_max_infer_ms INTEGER NOT NULL DEFAULT 0, dev_max_gap_ms   INTEGER NOT NULL DEFAULT 0,
        PRIMARY KEY (device_id, hour_ts)
    );
CREATE TABLE wake_samples (
        id INTEGER PRIMARY KEY AUTOINCREMENT,
        device_id TEXT NOT NULL,
        ts REAL NOT NULL,
        audio_file TEXT NOT NULL,
        kind TEXT NOT NULL DEFAULT 'candidate',
        label TEXT NOT NULL DEFAULT 'unreviewed',
        model TEXT,
        score REAL,
        threshold REAL,
        device_score REAL,
        trigger_source TEXT,
        FOREIGN KEY (device_id) REFERENCES devices(device_id)
    );
CREATE INDEX idx_device_logs_device_ts
        ON device_logs(device_id, ts DESC);
CREATE INDEX idx_turns_device_ts ON turns(device_id, ts DESC);
CREATE UNIQUE INDEX idx_users_ha_user_id
        ON users(ha_user_id) WHERE ha_user_id IS NOT NULL;
CREATE INDEX idx_wake_samples_device_ts
        ON wake_samples(device_id, ts DESC);
CREATE UNIQUE INDEX idx_users_oidc_identity ON users(oidc_issuer, oidc_subject) WHERE oidc_subject IS NOT NULL;
DELETE FROM "sqlite_sequence";
COMMIT;
