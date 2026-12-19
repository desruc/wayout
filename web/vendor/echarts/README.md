# Apache ECharts 6.1.0

`echarts.min.js` is the minified full build of [Apache ECharts](https://echarts.apache.org/)
6.1.0, copied unchanged from `dist/echarts.min.js`. It is vendored so the page
loads no assets from anywhere else.

| File | SHA-256 |
| --- | --- |
| `echarts.min.js` | `b66b25aeb4df84e33199dc21694014d336d222cbd9deb0e5a7c14bd6aa0d0fd0` |
| `LICENSE` | `634293835b43a6dd2094fa39182a3d9a6b9ca43b7fdb9ac354e8037af2a3093a` |
| `NOTICE` | `d491d358344f842685c1b1585970999db65fe30ecf7ef3867af8814f4016c016` |
| `licenses/LICENSE-d3` | `e1211892da0b0e0585b7aebe8f98c1274fba15bafe47fa1f4ee8a7a502c06304` |
| `licenses/LICENSE-zrender` | `a681e9d183c72b4af4856935893805eb48c08f0f5a3f260203db7444c20fb98a` |

## Where it comes from

- npm: <https://registry.npmjs.org/echarts/-/echarts-6.1.0.tgz>, whose
  published integrity is
  `sha512-q0yaFPggC9FUdsWH4blavRWFmxdrIodbkoKNAjJudAI6CA9gNPxHtV2RcZNEepZVlk4yvBYkOkbk6HIVpIyHZA==`.
  `echarts.min.js`, `LICENSE`, `NOTICE` and `licenses/LICENSE-d3` are the
  tarball's `package/dist/echarts.min.js`, `package/LICENSE`,
  `package/NOTICE` and `package/licenses/LICENSE-d3`.
- GitHub: the same files at the
  [`6.1.0` tag](https://github.com/apache/echarts/tree/6.1.0) of
  `apache/echarts` (commit `c5a48f5f97d23e5379720870b8444cd05b50ffb4`), the
  [6.1.0 release](https://github.com/apache/echarts/releases/tag/6.1.0).

The build bundles ZRender 6.1.0, which is BSD-3-Clause and whose licence
ECharts' `LICENSE` doesn't include. `licenses/LICENSE-zrender` is
`package/LICENSE` from <https://registry.npmjs.org/zrender/-/zrender-6.1.0.tgz>
(integrity
`sha512-oEGMDB6pOP2S6OwRR4PdVv610zrjnA3Bh+JnSG12fYJlBKjtNAoEb5fSUoCOOINlH96I2fU38/A2UpRKs67xYQ==`),
the same file as `LICENSE` at the
[`6.1.0` tag](https://github.com/ecomfe/zrender/tree/6.1.0) of
`ecomfe/zrender`.

## Checking it

Each tarball matched its published integrity, and each file above matched the
same file at its GitHub tag:

```sh
curl -sSfLO https://registry.npmjs.org/echarts/-/echarts-6.1.0.tgz
echo "sha512-$(openssl dgst -sha512 -binary echarts-6.1.0.tgz | base64)"
tar -xzf echarts-6.1.0.tgz package/dist/echarts.min.js
curl -sSfL https://raw.githubusercontent.com/apache/echarts/6.1.0/dist/echarts.min.js | shasum -a 256
shasum -a 256 package/dist/echarts.min.js web/vendor/echarts/echarts.min.js
```

To update, replace the files with those from a newer release, check them the
same way, and update this file.
