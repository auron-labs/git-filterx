# Changelog

## 0.1.0 (2027-01-01)


### ⚠ BREAKING CHANGES

* the binary, environment variables, config path and default backup directory now use git-filterx names. Backups under the old git-filter state directory are not listed or restored by default.

### Features

* add author filtering ([91f83aa](https://github.com/auron-labs/git-filterx/commit/91f83aa34fdaca2b1c1bbe11ff56c8731c4fc988))
* add conventional commit fixer ([59abc00](https://github.com/auron-labs/git-filterx/commit/59abc00bf09021fec990a66fb54cc2590b982906))
* add support for glob ([8e79757](https://github.com/auron-labs/git-filterx/commit/8e797570b1638cbca82a147dd7f83b4736041567))
* **conventional:** scope multi-word prefixes and infer more types ([e5bcbaa](https://github.com/auron-labs/git-filterx/commit/e5bcbaad238cf82cdc1b988b94ebf2595fc98ff2))
* **find:** add find command to list unexpected history paths ([6e41da2](https://github.com/auron-labs/git-filterx/commit/6e41da23c4f186aa3a2529d9909c7bb9c8e7ae99))
* implement first plan ([334a58a](https://github.com/auron-labs/git-filterx/commit/334a58a84ab173f2d1e8f45833518e941234dc02))
* init ([2b92379](https://github.com/auron-labs/git-filterx/commit/2b92379177d08812577f56a6237c88be7c15dd15))
* limit range ([ba1fb37](https://github.com/auron-labs/git-filterx/commit/ba1fb37cd5306405dbd61bce42db897eb970c92c))
* rename ([a4c7d19](https://github.com/auron-labs/git-filterx/commit/a4c7d19fc6c6d103f24631fab9852ed83fe54234))
* **scan:** show which rule selected each path and collapse tool refs ([929d7d9](https://github.com/auron-labs/git-filterx/commit/929d7d93f5d08a5c615fcf8b95c35b872b8eec2b))
* strip configured co-authored-by trailers from history ([28da39c](https://github.com/auron-labs/git-filterx/commit/28da39c3a7b49d45641a6bb877f2d26b7becc335))


### Bug Fixes

* expand backup path ([133d445](https://github.com/auron-labs/git-filterx/commit/133d44528a2d3aa3019ca6a56d9b6236d69cdefd))


### Miscellaneous Chores

* rename project to git-filterx ([dd82c8b](https://github.com/auron-labs/git-filterx/commit/dd82c8bca7c36798a7aa0378d20165176eba0eb2))
