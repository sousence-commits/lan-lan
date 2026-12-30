#pragma once
// MsvcCompat.h — MSVC 可移植性垫片（仅 MSVC 生效；不改动核心业务逻辑）
//
// 背景：核心层按 POSIX/MinGW 习惯编写，用到两个 MSVC 没有/会冲突的东西：
//   1) ssize_t —— POSIX 有，MSVC 没有。Windows 的 recv/send/recvfrom 返回 int，
//      这里用 int 兜底即可（语义一致，不会截断）。
//   2) windows.h 的 min/max 宏 —— 会把 std::min/std::max 破坏掉（C2589）。
//      用 NOMINMAX 关掉这两个宏。
//
// 本头通过 CMake 的 /FI 强制包含到每个编译单元的最前面，因此 NOMINMAX 一定在
// windows.h 之前生效；ssize_t 的 typedef 也只会在 MSVC 下引入。MinGW/GCC/Clang
// 本来就有 ssize_t，不受影响。
#if defined(_MSC_VER)
  #ifndef NOMINMAX
    #define NOMINMAX
  #endif
  // Windows socket API 返回 int；用它兜底 ssize_t（MSVC 未预定义此类型）
  typedef int ssize_t;
#endif