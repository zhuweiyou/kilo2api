//! 模型列表缓存：TTL 内复用，拉取失败回退旧值；同时维护免费模型集合给闸门用。

use std::collections::HashSet;
use std::sync::{Arc, RwLock};
use std::time::Instant;

use kilo2api_core::config::MODEL_CACHE_TTL;
use kilo2api_core::{HttpTransport, ModelInfo, Upstream};

#[derive(Default)]
pub struct Catalog {
    cache: RwLock<Option<(Vec<ModelInfo>, Instant)>>,
    free_ids: Arc<RwLock<HashSet<String>>>,
}

impl Catalog {
    pub fn new() -> Self {
        Self::default()
    }

    /// 免费模型集合（闸门里用，同步读取）。
    pub fn free_ids(&self) -> Arc<RwLock<HashSet<String>>> {
        Arc::clone(&self.free_ids)
    }

    /// 取模型列表；并发下可能重复拉取一次，但不会返回脏数据。
    pub async fn models<T: HttpTransport>(
        &self,
        upstream: &Upstream,
        transport: &T,
    ) -> Result<Vec<ModelInfo>, String> {
        if let Some((models, fetched_at)) = self.cached() {
            if fetched_at.elapsed() < MODEL_CACHE_TTL {
                return Ok(models);
            }
        }
        match upstream.models(transport).await {
            Ok(models) => {
                self.store(&models);
                Ok(models)
            }
            Err(error) => match self.cached() {
                Some((models, _)) => Ok(models),
                None => Err(error.to_string()),
            },
        }
    }

    fn cached(&self) -> Option<(Vec<ModelInfo>, Instant)> {
        self.cache
            .read()
            .ok()
            .and_then(|guard| guard.as_ref().cloned())
    }

    fn store(&self, models: &[ModelInfo]) {
        let free: HashSet<String> = models
            .iter()
            .filter(|model| model.free)
            .map(|model| model.id.clone())
            .collect();
        if let Ok(mut guard) = self.free_ids.write() {
            *guard = free;
        }
        if let Ok(mut guard) = self.cache.write() {
            *guard = Some((models.to_vec(), Instant::now()));
        }
    }
}
