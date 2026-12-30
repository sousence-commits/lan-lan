#pragma once
// Avatar.h — 为每个用户生成确定性默认头像（圆角色块 + 首字符）
// 颜色由名称哈希决定，同一用户名在不同会话/设备上得到一致头像。
#include <QPixmap>
#include <QString>

namespace Avatar {
QPixmap make(const QString& name, int size = 48);
}