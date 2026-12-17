#!/bin/sh
# 供 CMake dist 目标调用：按可复现要求打包 dist/<tag> 为 .tar.gz。
set -eu
dist_dir=$1
tag=$2
epoch=$3
tar --sort=name --mtime="@${epoch}" --owner=0 --group=0 --numeric-owner \
  -C "${dist_dir}" -cf - "${tag}" | gzip -n -9 > "${dist_dir}/${tag}.tar.gz"