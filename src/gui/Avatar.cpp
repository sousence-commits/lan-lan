// Avatar.cpp — QPainter 生成默认头像
#include "Avatar.h"
#include <QPainter>
#include <QColor>
#include <QFont>
#include <QByteArray>
#include <QBrush>
#include <QPen>

namespace Avatar {

// 确定性哈希（FNV-1a），保证跨会话稳定（不用 qHash，其带随机化）
static uint32_t fnv1a(const QString& s){
    uint32_t h = 2166136261u;
    const QByteArray utf8 = s.toUtf8();
    for(int i=0;i<utf8.size();i++){
        h ^= (uint8_t)utf8.at(i);
        h *= 16777619u;
    }
    return h;
}

QPixmap make(const QString& name, int size){
    uint32_t h = fnv1a(name);
    int hue = (int)(h % 360);
    // 柔和、易读的背景色
    QColor bg = QColor::fromHsv(hue, 110, 205);
    // 首字符：中文取第一个字；英文取首字母大写
    QString initial;
    if(name.isEmpty()) initial = "?";
    else {
        // 取第一个非空白字符
        int i=0;
        while(i<name.size() && name.at(i).isSpace()) i++;
        if(i<name.size()) initial = QString(name.at(i)).toUpper();
        else initial = "?";
    }

    QPixmap pm(size, size);
    pm.fill(Qt::transparent);
    QPainter p(&pm);
    p.setRenderHint(QPainter::Antialiasing);
    p.setRenderHint(QPainter::TextAntialiasing);

    // 圆角矩形背景 + 细描边
    QRectF r(0.5, 0.5, size-1, size-1);
    p.setBrush(bg);
    p.setPen(QColor(255,255,255,70));
    p.drawRoundedRect(r, size*0.22, size*0.22);

    // 首字符（白色粗体居中）。不设 family，依赖 Qt 字体回退（Win/macOS 都能渲染中文）
    QFont f;
    f.setPointSizeF(size * 0.42);
    f.setBold(true);
    p.setFont(f);
    p.setPen(QColor(255,255,255));
    p.drawText(pm.rect(), Qt::AlignCenter, initial);
    return pm;
}

} // namespace Avatar