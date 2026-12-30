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