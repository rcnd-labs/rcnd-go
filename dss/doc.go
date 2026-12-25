// Package dss 는 프로젝트가 공통으로 쓰는 데이터 구조(캐시 저장소, 맵 저장소)를 제공한다.
//
// 도메인과 무관한 범용 구조만 둔다. dss 는 utils 에만 의존한다.
//
// 캐시 저장소는 두 가지이다.
//   - LRUCacheStore : 항목 수 상한. 유효기간 없음
//   - CacheStore : 전체 크기 상한(바이트)과 항목별 유효기간(TTL). 저장소에서 읽는 사이에 갱신된 옛 값이 들어가지 않도록 Begin, PutIfCurrent 를 제공
package dss
