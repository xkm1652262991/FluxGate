// Package cache implements multi-level caching (L1 in-memory + L2 Redis) with singleflight
// deduplication and Redis Pub/Sub invalidation for FluxGate.
package cache
