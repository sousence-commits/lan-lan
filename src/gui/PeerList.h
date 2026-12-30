#pragma once
// PeerList.h — 左侧联系人列表（头像 + 名称 + IP + 在线状态），仿 QQ
#include <QWidget>
#include <QString>
#include "Peer.h"

class QListWidget;

class PeerList : public QWidget {
    Q_OBJECT
public:
    explicit PeerList(QWidget* parent=nullptr);
    void addOrUpdate(const lanc::Peer& p);
    void removePeer(const QString& key);
    void clear();
    QString selectedKey() const { return selectedKey_; }
    int onlineCount() const;
signals:
    void peerSelected(const QString& key);
private:
    void onItemClicked();
    QListWidget* list_;
    QString selectedKey_;
};