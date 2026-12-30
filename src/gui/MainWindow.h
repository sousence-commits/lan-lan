#pragma once
// MainWindow.h — 主窗口（QQ 风格布局：左侧联系人 / 右侧聊天 / 底部传输进度）
#include <QMainWindow>
#include <QTimer>
#include <QProgressBar>
#include <QLabel>
#include <QHash>
#include <QString>
#include "LNode.h"
#include "Peer.h"

class PeerList;
class ChatView;

class MainWindow : public QMainWindow {
    Q_OBJECT
public:
    explicit MainWindow(QWidget* parent=nullptr);
    ~MainWindow();
private slots:
    void pollEvents();
    void onPeerSelected(const QString& key);
    void onTextSend(const QString& text);
    void onFileSend();
    void onRefresh();
private:
    void setupUi();
    bool findPeerByKey(const QString& key, lanc::Peer& out);
    void handleFileOffer(const lanc::Event& e);

    QString selectedPeerKey_;
    lanc::LNode node_;
    QTimer* timer_;
    PeerList* peerList_;
    ChatView* chat_;
    QProgressBar* progBar_;
    QLabel* speedLabel_;

    struct TInfo { QString fileName; quint64 total=0; quint64 done=0; bool incoming=false; double speed=0; };
    QHash<quint32, TInfo> transfers_;
};