# Changelog

## 0.1.0 (2026-12-22)


### Features

* add `wayout snapshot --raw` to capture the proc files and Docker data Wayout reads ([#14](https://github.com/desruc/wayout/issues/14)) ([6f779b7](https://github.com/desruc/wayout/commit/6f779b751a1b47ffc7a282d79517d7897ec90e57))
* add a read-only Docker API client for containers and networks ([#10](https://github.com/desruc/wayout/issues/10)) ([31eaa32](https://github.com/desruc/wayout/commit/31eaa324d14b19b0083ce7b5d7441b63f4370f31))
* add project skeleton with version flag ([#1](https://github.com/desruc/wayout/issues/1)) ([088a99b](https://github.com/desruc/wayout/commit/088a99b1a4dd192025368de82d6a7fa185a75ba8))
* add the SQLite database that will hold Wayout's traffic history ([#15](https://github.com/desruc/wayout/issues/15)) ([ee8319b](https://github.com/desruc/wayout/commit/ee8319b9349f5ea371dfe5933c4d48d8a280b9dc))
* attribute each connection to the container that made it, and drop everything inside a tunnel ([#22](https://github.com/desruc/wayout/issues/22)) ([1b68a82](https://github.com/desruc/wayout/commit/1b68a82356cc699ec20d539286ba9e63ef8e7fb5))
* check the exit IP of each route against a majority of IP providers ([#19](https://github.com/desruc/wayout/issues/19)) ([66ff74c](https://github.com/desruc/wayout/commit/66ff74cd50c8216e630bc291bccf63484457149b))
* delete history older than `WAYOUT_RETENTION` and report the database size ([#20](https://github.com/desruc/wayout/issues/20)) ([d238416](https://github.com/desruc/wayout/commit/d23841603426298e5f280c2e4da53d6788b2e194))
* detect HTTP and SOCKS5 proxies by asking them for their exit IP ([#17](https://github.com/desruc/wayout/issues/17)) ([46eeff6](https://github.com/desruc/wayout/commit/46eeff6293a95964d5d6ed8f4061a6f30527dc38))
* keep showing a container as using its proxy for 24 hours after it last did, and say when that was ([#39](https://github.com/desruc/wayout/issues/39)) ([4f1c9e9](https://github.com/desruc/wayout/commit/4f1c9e98a66bf8a6adbdaf29757096aa16407fae))
* name the network that owns each public destination on the page, from an offline DB-IP database built into the image ([#37](https://github.com/desruc/wayout/issues/37)) ([020a970](https://github.com/desruc/wayout/commit/020a9705f95cc70464c08238d1e89361aa707e3c))
* parse IPv4 connection-table entries from nf_conntrack ([#8](https://github.com/desruc/wayout/issues/8)) ([66dc87d](https://github.com/desruc/wayout/commit/66dc87d16aebd3a3bcb07b078bd123971ec58218))
* parse per-interface traffic counters and detect tunnel interfaces ([#7](https://github.com/desruc/wayout/issues/7)) ([f15c270](https://github.com/desruc/wayout/commit/f15c270f62b20382910b2543866e5b79186bd37f))
* publish the Wayout Docker image to Docker Hub ([#12](https://github.com/desruc/wayout/issues/12)) ([25a1e06](https://github.com/desruc/wayout/commit/25a1e060aa6d9b09dd0fb2d0b0c04b76d3906b85))
* read configuration from environment variables with clear errors ([#5](https://github.com/desruc/wayout/issues/5)) ([c017367](https://github.com/desruc/wayout/commit/c017367e8d69d7928d4f4cadcebde60518bc5906))
* read connection tables and interface counters from a process's proc directory ([#9](https://github.com/desruc/wayout/issues/9)) ([1a53442](https://github.com/desruc/wayout/commit/1a53442bd661858df43459ec5b8a4d99f9289bdc))
* record traffic, connections and routes every minute with wayout run, and print the current picture with wayout dump ([#27](https://github.com/desruc/wayout/issues/27)) ([29d2527](https://github.com/desruc/wayout/commit/29d2527c0457154b3dd81ad6606cd229d0611933))
* redact IP addresses from logs unless debug is on ([#6](https://github.com/desruc/wayout/issues/6)) ([40a3538](https://github.com/desruc/wayout/commit/40a35384f24230346ad6667438805e2c2fcbc516))
* sanitise snapshots by default and add `wayout sanitise` for raw ones ([#16](https://github.com/desruc/wayout/issues/16)) ([bf2295b](https://github.com/desruc/wayout/commit/bf2295b13f652c0a9070e1ca8e4b0459142469ce))
* serve a health check on WAYOUT_LISTEN from wayout run, and stop the server and collector together ([#29](https://github.com/desruc/wayout/issues/29)) ([4cf0583](https://github.com/desruc/wayout/commit/4cf0583e469c610652ee8a7be0949075e0af1e03))
* serve container traffic and flows for 1h, 24h, 7d or 30d, and take the same range on /api/containers ([#34](https://github.com/desruc/wayout/issues/34)) ([53fd0fc](https://github.com/desruc/wayout/commit/53fd0fc7193444493ae5514860f73536ede71d60))
* serve the page at / with the route header, each route's exit IP and status, and a range picker ([#32](https://github.com/desruc/wayout/issues/32)) ([0907a01](https://github.com/desruc/wayout/commit/0907a01efa52e2cc16e32a73189b91518ad974fd))
* serve the route summary and container rows for the page at /api/summary and /api/containers ([#31](https://github.com/desruc/wayout/issues/31)) ([88e6f04](https://github.com/desruc/wayout/commit/88e6f04e4a47b398a8bd9941455c6bc501c34181))
* show one row per container on the page with its route, bypasses, a traffic chart and top destinations ([#36](https://github.com/desruc/wayout/issues/36)) ([155b41e](https://github.com/desruc/wayout/commit/155b41e58aa3216029da06751fb802686339174d))
* show where each container's traffic goes, through which way out, as a flow diagram on the page ([#35](https://github.com/desruc/wayout/issues/35)) ([1175938](https://github.com/desruc/wayout/commit/1175938a62af8606128269e3fefb64daf71f877d))
* turn 10-second samples into per-minute traffic and destination rows ([#24](https://github.com/desruc/wayout/issues/24)) ([7c4c37b](https://github.com/desruc/wayout/commit/7c4c37b037e1f74bc9bfc778b6733d63c1ce1a6d))
* work out how each container's traffic leaves, and flag connections that bypass its proxy ([#25](https://github.com/desruc/wayout/issues/25)) ([9146ec5](https://github.com/desruc/wayout/commit/9146ec54f0f590fa9dc4116508643dedca646c27))
* work out which network namespace each container is in and whether it has a VPN tunnel ([#21](https://github.com/desruc/wayout/issues/21)) ([ca4f2e2](https://github.com/desruc/wayout/commit/ca4f2e2974ae06359100e49415a07aec29458d5e))


### Bug Fixes

* refuse to start without --pid=host before creating the database or warning about every container ([#30](https://github.com/desruc/wayout/issues/30)) ([9410794](https://github.com/desruc/wayout/commit/9410794a4db09b79805efb88561a3a2de8783001))
* treat a proxy that is too slow for its probe as a possible proxy ([#38](https://github.com/desruc/wayout/issues/38)) ([ca03f91](https://github.com/desruc/wayout/commit/ca03f917b18cdb6aed4866746d005a490ac97ea8))


### Performance Improvements

* keep per-day destination totals so a 30-day range reads in about a second instead of 17 ([#33](https://github.com/desruc/wayout/issues/33)) ([c56a808](https://github.com/desruc/wayout/commit/c56a808cb8dea0a0a402bd863ce6e3e616de42e3))
