# 兼容入口：真正的编译/测试由 CMake 统一驱动（ADR-449；见 CMakeLists.txt 与 cmake/）。
# 推荐直接用：
#   cmake -S . -B build
#   cmake --build build -j
#   cmake --build build -j --target test
CMAKE ?= cmake
BUILD_DIR ?= build

# 仅当调用方显式传入（命令行或环境变量）时覆盖 CMake 缓存变量；否则由 CMake 自己从 git 计算。
CONFIGURE_FLAGS :=
ifneq ($(strip $(VERSION)),)
CONFIGURE_FLAGS += -DZEOKEEL_VERSION=$(VERSION)
endif
ifneq ($(strip $(COMMIT)),)
CONFIGURE_FLAGS += -DZEOKEEL_COMMIT=$(COMMIT)
endif
ifneq ($(strip $(SOURCE_DATE_EPOCH)),)
CONFIGURE_FLAGS += -DZEOKEEL_SOURCE_DATE_EPOCH=$(SOURCE_DATE_EPOCH)
endif
ifneq ($(strip $(DIST_ARCHS)),)
CONFIGURE_FLAGS += "-DZEOKEEL_DIST_ARCHS=$(DIST_ARCHS)"
endif
ifneq ($(strip $(IMAGE)),)
CONFIGURE_FLAGS += -DZEOKEEL_IMAGE=$(IMAGE)
endif
ifneq ($(strip $(IMAGE_PLATFORMS)),)
CONFIGURE_FLAGS += -DZEOKEEL_IMAGE_PLATFORMS=$(IMAGE_PLATFORMS)
endif
ifneq ($(strip $(FUZZTIME)),)
CONFIGURE_FLAGS += -DZEOKEEL_FUZZTIME=$(FUZZTIME)
endif
ifneq ($(strip $(E2E_SHARDS)),)
CONFIGURE_FLAGS += -DZEOKEEL_E2E_SHARDS=$(E2E_SHARDS)
endif
ifneq ($(strip $(ZEOKEEL_TEST_SHARDS)),)
CONFIGURE_FLAGS += -DZEOKEEL_TEST_SHARDS=$(ZEOKEEL_TEST_SHARDS)
endif
ifneq ($(strip $(ZEOKEEL_TEST_SHARD)),)
CONFIGURE_FLAGS += -DZEOKEEL_TEST_SHARD=$(ZEOKEEL_TEST_SHARD)
endif

CMAKE_TARGETS := build test test-short test-fast test-e2e test-dev \
	brand-assets brand-apply test-browser-extension package-browser-extension \
	archcheck webcheck fmt lint versioncheck routecheck speccheck \
	notices deploy-sync web-build dist image image-oci fuzz chaos perf

.PHONY: configure all test-playwright $(CMAKE_TARGETS)

configure:
	@if [ ! -f "$(BUILD_DIR)/CMakeCache.txt" ] || [ -n "$(CONFIGURE_FLAGS)" ]; then \
	  $(CMAKE) -S . -B "$(BUILD_DIR)" $(CONFIGURE_FLAGS); \
	fi

$(CMAKE_TARGETS): configure
	$(CMAKE) --build "$(BUILD_DIR)" -j --target $@

all: configure
	$(CMAKE) --build "$(BUILD_DIR)" -j --target check-go check-web test zeokeel

# test-playwright 保持旧语义：先安装 Playwright 依赖与 Chromium，再运行测试。
test-playwright: configure
	$(CMAKE) --build "$(BUILD_DIR)" --target playwright-install
	$(CMAKE) --build "$(BUILD_DIR)" --target test-playwright
