#!/usr/bin/env bash
# Builds a server, Triptych's or TAKP's, for Linux with the system's compiler.
#
# Build on an old enough system: the programs need its glibc or a newer one.
# The workflow uses Debian 12, which is older than any SteamOS in use.
# Usage: compile.sh <folder with the server's CMakeLists.txt> <build folder>
set -euo pipefail
src=$(cd "${1:?server source}" && pwd)
build=$(mkdir -p "${2:?build folder}" && cd "$2" && pwd)

# TAKP's server leaves out the programs that write the client's spell and skill
# files unless it is told to build them.
cmake -S "$src" -B "$build" -G Ninja -DCMAKE_BUILD_TYPE=Release -DEQEMU_BUILD_LOGIN=ON \
	-DEQEMU_BUILD_CLIENT_FILES=ON -DEQEMU_PREFER_LUA=OFF
# Without LuaJIT the server falls back to Lua 5.1, which lacks the bit library
# some quests use.
if ! grep -q '^LUAJIT_LIBRARY:FILEPATH=/' "$build/CMakeCache.txt"; then
	echo "::error::LuaJIT was not found (install libluajit-5.1-dev)" >&2
	exit 1
fi
cmake --build "$build" --parallel "${BUILD_JOBS:-$(nproc)}"
if ! ldd "$build/bin/zone" | grep -q libluajit; then
	echo "::error::zone was not built with LuaJIT" >&2
	exit 1
fi
