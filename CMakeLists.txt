cmake_minimum_required(VERSION 3.16)
project(LanChat LANGUAGES CXX)

set(CMAKE_CXX_STANDARD 17)
set(CMAKE_CXX_STANDARD_REQUIRED ON)
set(CMAKE_CXX_EXTENSIONS OFF)

if(MSVC)
    add_compile_options(/utf-8 /W4)
else()
    add_compile_options(-Wall -Wextra)
endif()

# ---------- 平台目录约定 ----------
# Windows: build_window / app_window；macOS: build_mac / app_mac；其它: build_linux / app_linux
if(WIN32)
    set(PLATFORM_TAG "window")
    set(LAUNCH_SCRIPT "启动网页版.bat")
elseif(APPLE)
    set(PLATFORM_TAG "mac")
    set(LAUNCH_SCRIPT "启动网页版.command")
else()
    set(PLATFORM_TAG "linux")
    set(LAUNCH_SCRIPT "启动网页版.command")
endif()
set(APP_DIR "${CMAKE_CURRENT_SOURCE_DIR}/app_${PLATFORM_TAG}")
set(EXPECTED_BUILD_DIR "${CMAKE_CURRENT_SOURCE_DIR}/build_${PLATFORM_TAG}")
file(MAKE_DIRECTORY "${APP_DIR}")
if(NOT CMAKE_BINARY_DIR STREQUAL EXPECTED_BUILD_DIR)
    message(STATUS "提示：推荐构建目录为 build_${PLATFORM_TAG}（根目录执行 build.command / build.bat 会自动使用）")
endif()

# ---------- 核心库（零依赖，仅标准库 + OS socket API） ----------
add_library(lan_core STATIC
    src/core/NetUtils.cpp
    src/core/Discovery.cpp
    src/core/FileTransfer.cpp
    src/core/LNode.cpp
)
target_include_directories(lan_core PUBLIC src/core)
if(WIN32)
    target_link_libraries(lan_core PUBLIC ws2_32 iphlpapi)
endif()
# MSVC 兼容垫片：核心层用 ssize_t（MSVC 无）且 std::min/max 会被 windows.h 宏破坏。
# 通过 /FI 强制把 MsvcCompat.h 注入每个编译单元最前面（仅 MSVC 生效，不改核心逻辑）。
if(MSVC)
    target_compile_options(lan_core PRIVATE "/FI${CMAKE_CURRENT_SOURCE_DIR}/src/core/MsvcCompat.h")
endif()

# ---------- 核心层端到端测试 ----------
add_executable(core_test src/test/core_test.cpp)
target_link_libraries(core_test PRIVATE lan_core)

# ---------- 网页版服务端（核心层 + 内置 HTTP/SSE 服务，浏览器当界面） ----------
add_executable(lanserve src/server/lanserve.cpp)
target_link_libraries(lanserve PRIVATE lan_core)
if(MSVC)
    target_compile_options(lanserve PRIVATE "/FI${CMAKE_CURRENT_SOURCE_DIR}/src/core/MsvcCompat.h")
endif()
if(WIN32)
    set_target_properties(lanserve PROPERTIES WIN32_EXECUTABLE OFF)  # 控制台程序，便于看日志
endif()

# 可执行文件直接输出到对应平台的 app 目录（各配置都覆盖，避免 VS 追加 Release/ 子目录）
set_target_properties(lanserve PROPERTIES
    RUNTIME_OUTPUT_DIRECTORY "${APP_DIR}"
    RUNTIME_OUTPUT_DIRECTORY_DEBUG "${APP_DIR}"
    RUNTIME_OUTPUT_DIRECTORY_RELEASE "${APP_DIR}"
    RUNTIME_OUTPUT_DIRECTORY_RELWITHDEBINFO "${APP_DIR}"
    RUNTIME_OUTPUT_DIRECTORY_MINSIZEREL "${APP_DIR}"
)

# 每次构建都同步交付目录：web/ 静态资源 + 对应平台的启动脚本
add_custom_target(app_assets ALL
    COMMAND ${CMAKE_COMMAND} -E make_directory "${APP_DIR}/web"
    COMMAND ${CMAKE_COMMAND} -E copy_directory "${CMAKE_CURRENT_SOURCE_DIR}/web" "${APP_DIR}/web"
    COMMAND ${CMAKE_COMMAND} -E copy_if_different
            "${CMAKE_CURRENT_SOURCE_DIR}/scripts/${LAUNCH_SCRIPT}" "${APP_DIR}/${LAUNCH_SCRIPT}"
    COMMENT "同步交付目录 app_${PLATFORM_TAG}"
)
if(APPLE)
    add_custom_command(TARGET app_assets POST_BUILD
        COMMAND chmod +x "${APP_DIR}/${LAUNCH_SCRIPT}"
    )
endif()
add_dependencies(lanserve app_assets)