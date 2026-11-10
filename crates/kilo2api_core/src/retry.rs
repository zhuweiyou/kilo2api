//! 重试策略：只有 429/5xx 值得重试，`Retry-After` 优先，上限 10 秒。

use std::time::Duration;

pub fn retryable(status: u16) -> bool {
    matches!(status, 429 | 500 | 502 | 503 | 504)
}

/// 指数退避 300ms / 600ms / 1200ms，上限 3 秒。
pub fn backoff(attempt: usize) -> Duration {
    let millis = 300u64.checked_shl(attempt.min(3) as u32).unwrap_or(2400);
    Duration::from_millis(millis.min(2400)).min(Duration::from_secs(3))
}

/// 解析 `Retry-After`（只认秒数；HTTP 日期格式罕见，按无值处理）。
pub fn retry_after(value: Option<&str>) -> Option<Duration> {
    let seconds = value?.trim().parse::<u64>().ok()?;
    if seconds == 0 {
        return None;
    }
    Some(Duration::from_secs(seconds.min(10)))
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn classifies_statuses() {
        assert!(retryable(429));
        assert!(retryable(500));
        assert!(retryable(503));
        assert!(!retryable(400));
        assert!(!retryable(401));
        assert!(!retryable(200));
    }

    #[test]
    fn backoff_is_bounded() {
        assert_eq!(backoff(0), Duration::from_millis(300));
        assert_eq!(backoff(1), Duration::from_millis(600));
        assert_eq!(backoff(2), Duration::from_millis(1200));
        assert_eq!(backoff(3), Duration::from_millis(2400));
        assert_eq!(backoff(9), Duration::from_millis(2400));
    }

    #[test]
    fn retry_after_parsing() {
        assert_eq!(retry_after(Some("3")), Some(Duration::from_secs(3)));
        assert_eq!(retry_after(Some("120")), Some(Duration::from_secs(10)));
        assert_eq!(retry_after(Some("0")), None);
        assert_eq!(retry_after(Some("soon")), None);
        assert_eq!(retry_after(None), None);
    }
}
