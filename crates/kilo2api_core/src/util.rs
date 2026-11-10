//! 随机 id 生成。任务 id 只用于上游归因，不需要密码学强度，
//! 所以用时间 + 计数器 + 地址熵的 xorshift，避免给 wasm 目标引入 getrandom。

use std::sync::OnceLock;
use std::sync::atomic::{AtomicU64, Ordering};
use std::time::{SystemTime, UNIX_EPOCH};

static STATE: AtomicU64 = AtomicU64::new(0);
static COUNTER: AtomicU64 = AtomicU64::new(0x9E37_79B9_7F4A_7C15);

fn seed() -> u64 {
    let nanos = SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|duration| duration.as_nanos() as u64)
        .unwrap_or(0);
    let counter = COUNTER.fetch_add(1, Ordering::Relaxed);
    let address = (&COUNTER as *const AtomicU64 as usize) as u64;
    nanos ^ counter.rotate_left(17) ^ address.rotate_left(31) ^ 0xD1B5_4A32_D192_ED03
}

fn next_u64() -> u64 {
    let mut state = STATE.load(Ordering::Relaxed);
    if state == 0 {
        state = seed() | 1;
    }
    state ^= state << 13;
    state ^= state >> 7;
    state ^= state << 17;
    STATE.store(state, Ordering::Relaxed);
    state
}

/// 随机 hex 字符串（长度 = `bytes * 2`）。
pub fn random_hex(bytes: usize) -> String {
    let mut out = String::with_capacity(bytes * 2);
    for _ in 0..bytes {
        out.push_str(&format!("{:02x}", (next_u64() & 0xff) as u8));
    }
    out
}

/// v4 形状的 uuid（与官方客户端 task id 形态一致）。
pub fn uuid_v4() -> String {
    let mut data = [0u8; 16];
    for chunk in data.chunks_mut(8) {
        let value = next_u64().to_be_bytes();
        chunk.copy_from_slice(&value[..chunk.len()]);
    }
    data[6] = (data[6] & 0x0f) | 0x40;
    data[8] = (data[8] & 0x3f) | 0x80;
    format!(
        "{:02x}{:02x}{:02x}{:02x}-{:02x}{:02x}-{:02x}{:02x}-{:02x}{:02x}-{:02x}{:02x}{:02x}{:02x}{:02x}{:02x}",
        data[0],
        data[1],
        data[2],
        data[3],
        data[4],
        data[5],
        data[6],
        data[7],
        data[8],
        data[9],
        data[10],
        data[11],
        data[12],
        data[13],
        data[14],
        data[15]
    )
}

/// 进程级的机器 id（`X-KILOCODE-MACHINEID`）。
pub fn machine_id() -> &'static str {
    static MACHINE_ID: OnceLock<String> = OnceLock::new();
    MACHINE_ID.get_or_init(|| random_hex(16))
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn uuid_shape() {
        let id = uuid_v4();
        let parts: Vec<_> = id.split('-').collect();
        assert_eq!(parts.len(), 5);
        assert_eq!(&parts[2][..1], "4");
        assert!(id.chars().all(|c| c == '-' || c.is_ascii_hexdigit()));
        assert_ne!(uuid_v4(), uuid_v4());
    }

    #[test]
    fn hex_length_and_uniqueness() {
        assert_eq!(random_hex(16).len(), 32);
        assert_ne!(random_hex(8), random_hex(8));
        assert_eq!(machine_id(), machine_id());
    }
}
