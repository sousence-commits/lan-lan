// MainWindow.cpp — 主窗口实现
#include "MainWindow.h"
#include "PeerList.h"
#include "ChatView.h"
#include "Avatar.h"
#include <cstdio>
#include "MainWindow.moc"
#include <QHBoxLayout>
#include <QStatusBar>
#include <QMenuBar>
#include <QMenu>
#include <QAction>
#include <QLabel>
#include <QProgressBar>
#include <QMessageBox>
#include <QFileDialog>
#include <QTimer>
#include <QApplication>
#include <QStyleFactory>
#include <QFileInfo>

MainWindow::MainWindow(QWidget* parent) : QMainWindow(parent){
    fprintf(stderr, "[mw] ctor begin\n"); fflush(stderr);
    setupUi();
    fprintf(stderr, "[mw] setupUi done\n"); fflush(stderr);
    // 使用默认配置启动节点（autoAccept=false：文件接收需用户确认；显示名=计算机名）
    bool ok = node_.start();
    fprintf(stderr, "[mw] node_.start() returned %d\n", (int)ok); fflush(stderr);

    timer_ = new QTimer(this);
    timer_->setInterval(30);
    connect(timer_, &QTimer::timeout, this, &MainWindow::pollEvents);
    timer_->start();
    fprintf(stderr, "[mw] ctor end\n"); fflush(stderr);
}

MainWindow::~MainWindow(){
    node_.stop();
}

void MainWindow::setupUi(){
    fprintf(stderr, "[ui] setupUi begin\n"); fflush(stderr);
    // 本机信息
    fprintf(stderr, "[ui] calling node_.self()\n"); fflush(stderr);
    const auto& self = node_.self();
    fprintf(stderr, "[ui] self obtained, computerName=%s ip=%s\n", self.computerName.c_str(), self.preferredIp.c_str()); fflush(stderr);
    QString localName = QString::fromStdString(self.computerName);
    QString localIp   = QString::fromStdString(self.preferredIp);
    fprintf(stderr, "[ui] QStrings made\n"); fflush(stderr);
    // 分步测试 setWindowTitle
    fprintf(stderr, "[ui] step1: simple setWindowTitle\n"); fflush(stderr);
    setWindowTitle(QString("ABC"));
    fprintf(stderr, "[ui] step2: simple title OK\n"); fflush(stderr);
    // 测试 .arg() 是否崩溃
    fprintf(stderr, "[ui] step3a: test simple .arg()\n"); fflush(stderr);
    QString t1 = QString("Hello %1").arg(localName);
    fprintf(stderr, "[ui] step3b: simple .arg() OK, t1=%s\n", qPrintable(t1)); fflush(stderr);
    QString title = QString("LanChat  -  %1 (%2)").arg(localName, localIp);
    fprintf(stderr, "[ui] step3c: two-arg title built, len=%d\n", title.size()); fflush(stderr);
    setWindowTitle(title);
    fprintf(stderr, "[ui] step4: formatted title set\n"); fflush(stderr);

    auto* central = new QWidget;
    auto* hl = new QHBoxLayout(central);
    hl->setContentsMargins(6,6,6,6);
    fprintf(stderr, "[ui] before PeerList\n"); fflush(stderr);
    peerList_ = new PeerList;
    fprintf(stderr, "[ui] PeerList done\n"); fflush(stderr);
    chat_ = new ChatView;
    fprintf(stderr, "[ui] ChatView done\n"); fflush(stderr);
    hl->addWidget(peerList_);
    hl->addSpacing(4);
    hl->addWidget(chat_, 1);
    setCentralWidget(central);
    fprintf(stderr, "[ui] central widget set\n"); fflush(stderr);

    // 状态栏：本机名/IP + 速度 + 进度条
    auto* localLbl = new QLabel(QString("本机: %1  [%2]").arg(localName, localIp));
    statusBar()->addPermanentWidget(localLbl);
    speedLabel_ = new QLabel("速度: --");
    statusBar()->addPermanentWidget(speedLabel_);
    progBar_ = new QProgressBar;
    progBar_->setMaximumWidth(180);
    progBar_->setValue(0);
    progBar_->setVisible(false);
    statusBar()->addPermanentWidget(progBar_);

    // 菜单
    auto* menu = menuBar()->addMenu("工具");
    menu->addAction("刷新联系人", this, &MainWindow::onRefresh);
    menu->addSeparator();
    QAction* aboutAct = menu->addAction("关于");
    connect(aboutAct, &QAction::triggered, this, [this, localName, localIp]{
        QMessageBox::about(this, "关于 局域网通信",
            QString("局域网通信 (LanChat)\n仿飞鸽传书 · Qt6/C++\n"
                    "UDP 发现 + TCP 并行多流文件传输\n本机: %1  IP: %2").arg(localName, localIp));
    });
    menu->addSeparator();
    menu->addAction("退出", this, &QWidget::close);

    connect(peerList_, &PeerList::peerSelected, this, &MainWindow::onPeerSelected);
    connect(chat_, &ChatView::textSendRequested, this, &MainWindow::onTextSend);
    connect(chat_, &ChatView::fileSendRequested, this, &MainWindow::onFileSend);

    // 初始提示
    chat_->appendSystem("等待局域网内的其它节点…（点“工具→刷新联系人”可主动探测）");
}

bool MainWindow::findPeerByKey(const QString& key, lanc::Peer& out){
    auto ps = node_.peers();
    for(const auto& p : ps){
        if(QString::fromStdString(p.key)==key){ out=p; return true; }
    }
    return false;
}

void MainWindow::pollEvents(){
    std::vector<lanc::Event> evs;
    int n = node_.pollEvents(evs);
    if(n<=0) return;
    for(auto& e : evs){
        switch(e.type){
        case lanc::EvType::PeerJoin: {
            lanc::Peer p;
            if(findPeerByKey(QString::fromStdString(e.peerId), p)){
                peerList_->addOrUpdate(p);
            } else {
                // 兜底：用事件字段构造
                lanc::Peer q; q.key=e.peerId; q.name=e.peerName; q.ip=e.peerIp; q.online=true; q.os=e.status;
                peerList_->addOrUpdate(q);
            }
            chat_->appendSystem(QString("🟢 %1 已上线 (%2)").arg(QString::fromStdString(e.peerName), QString::fromStdString(e.peerIp)));
            break;
        }
        case lanc::EvType::PeerLeave: {
            peerList_->removePeer(QString::fromStdString(e.peerId));
            chat_->appendSystem(QString("🔴 %1 已离线").arg(QString::fromStdString(e.peerName)));
            break;
        }
        case lanc::EvType::TextIn: {
            chat_->appendIncoming(QString::fromStdString(e.peerName), QString::fromStdString(e.text));
            break;
        }
        case lanc::EvType::FileOfferIn: {
            handleFileOffer(e);
            break;
        }
        case lanc::EvType::FileProgress: {
            auto it = transfers_.find(e.fileId);
            if(it!=transfers_.end()){
                it->done = e.transferred;
                it->speed = e.speedBps;
                if(e.total>0){
                    int pct = (int)(e.transferred*100/e.total);
                    progBar_->setValue(pct);
                    progBar_->setVisible(true);
                    QString sp = it->speed>0 ? QString("%1 MB/s").arg(it->speed/1024.0/1024.0, 0, 'f', 1) : "--";
                    speedLabel_->setText(QString("速度: %1  %2%").arg(sp).arg(pct));
                }
            }
            break;
        }
        case lanc::EvType::TransferDone: {
            auto it = transfers_.find(e.fileId);
            QString fn = it!=transfers_.end() ? it->fileName : QString::fromStdString(e.fileName);
            chat_->appendFileEvent(QString("✅ %1 传输完成").arg(fn));
            transfers_.remove(e.fileId);
            progBar_->setVisible(false);
            speedLabel_->setText("速度: --");
            break;
        }
        case lanc::EvType::TransferFail: {
            auto it = transfers_.find(e.fileId);
            QString fn = it!=transfers_.end() ? it->fileName : QString::fromStdString(e.fileName);
            chat_->appendFileEvent(QString("❌ %1 失败: %2").arg(fn, QString::fromStdString(e.reason)));
            transfers_.remove(e.fileId);
            progBar_->setVisible(false);
            speedLabel_->setText("速度: --");
            break;
        }
        case lanc::EvType::FileAckIn: {
            // 接收端回执：status=0 就绪(对方准备好接收), status=1 拒绝
            QString fn = QString::fromStdString(e.fileName);
            if(e.status==0){
                chat_->appendSystem(QString("📬 %1 已就绪，开始发送 %2").arg(QString::fromStdString(e.peerName), fn));
            } else {
                chat_->appendFileEvent(QString("🚫 %1 拒绝了 %2").arg(QString::fromStdString(e.peerName), fn));
                transfers_.remove(e.fileId);
                progBar_->setVisible(false);
                speedLabel_->setText("速度: --");
            }
            break;
        }
        case lanc::EvType::FileDoneIn: {
            chat_->appendFileEvent(QString("📨 对方已确认收完: %1").arg(QString::fromStdString(e.fileName)));
            break;
        }
        case lanc::EvType::Log: {
            chat_->appendSystem(QString::fromStdString(e.text));
            break;
        }
        }
    }
}

void MainWindow::handleFileOffer(const lanc::Event& e){
    QString fn = QString::fromStdString(e.fileName);
    quint64 sz = e.fileSize;
    QString peer = QString::fromStdString(e.peerName);
    QString sizeStr;
    if(sz>=1024*1024*1024) sizeStr=QString("%1 GB").arg(sz/1024.0/1024.0/1024.0,0,'f',1);
    else if(sz>=1024*1024)  sizeStr=QString("%1 MB").arg(sz/1024.0/1024.0,0,'f',1);
    else                    sizeStr=QString("%1 KB").arg(sz/1024.0,0,'f',1);

    int ret = QMessageBox::question(this, "接收文件",
        QString("%1 想向你发送文件:\n%2\n大小: %3\n\n是否接收？").arg(peer, fn, sizeStr),
        QMessageBox::Yes | QMessageBox::No, QMessageBox::Yes);

    transfers_[e.fileId] = {fn, sz, 0, true, 0};
    if(ret==QMessageBox::Yes){
        node_.acceptFile(e.fileId);
        chat_->appendFileEvent(QString("⬇️ 正在接收 %1 (%2)…").arg(fn, sizeStr));
    } else {
        node_.rejectFile(e.fileId, "用户拒绝接收");
        chat_->appendFileEvent(QString("🚫 已拒绝 %1 的文件").arg(peer));
    }
}

void MainWindow::onPeerSelected(const QString& key){
    selectedPeerKey_ = key;
    lanc::Peer p;
    if(findPeerByKey(key, p)){
        chat_->setPeerTitle(QString::fromStdString(p.name));
    }
}

void MainWindow::onTextSend(const QString& text){
    if(selectedPeerKey_.isEmpty()){
        chat_->appendSystem("请先在左侧选择一个联系人");
        return;
    }
    lanc::Peer p;
    if(!findPeerByKey(selectedPeerKey_, p)){
        chat_->appendSystem("联系人已离线");
        return;
    }
    bool ok = node_.sendText(p, text.toStdString());
    chat_->appendOutgoing(text);
    if(!ok) chat_->appendSystem("发送失败（连接对端失败）");
}

void MainWindow::onFileSend(){
    if(selectedPeerKey_.isEmpty()){
        chat_->appendSystem("请先在左侧选择一个联系人");
        return;
    }
    lanc::Peer p;
    if(!findPeerByKey(selectedPeerKey_, p)){
        chat_->appendSystem("联系人已离线");
        return;
    }
    QString path = QFileDialog::getOpenFileName(this, "选择要发送的文件", QString(), "所有文件 (*.*)");
    if(path.isEmpty()) return;
    uint32_t fid = node_.sendFile(p, path.toStdString());
    if(fid==0){
        chat_->appendSystem("发送文件失败（无法读取源文件或连接失败）");
        return;
    }
    // 估算大小
    quint64 sz = 0;
    // 简单：用 QFileInfo
    QFileInfo fi(path);
    sz = (quint64)fi.size();
    transfers_[fid] = { fi.fileName(), sz, 0, false, 0 };
    chat_->appendOutgoing(QString("📤 发送文件: %1").arg(fi.fileName()));
}

void MainWindow::onRefresh(){
    node_.refresh();
    chat_->appendSystem("已发送探测，等待回应…");
}