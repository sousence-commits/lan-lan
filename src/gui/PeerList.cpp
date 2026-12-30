// PeerList.cpp — 联系人列表实现
#include "PeerList.h"
#include "Avatar.h"
#include <QListWidget>
#include <QVBoxLayout>
#include <QListWidgetItem>
#include <QIcon>
#include <QStyle>

PeerList::PeerList(QWidget* parent) : QWidget(parent){
    list_ = new QListWidget(this);
    list_->setIconSize(QSize(36,36));
    list_->setSelectionMode(QAbstractItemView::SingleSelection);
    list_->setUniformItemSizes(false);
    list_->setFrameStyle(QFrame::StyledPanel);
    auto* lay = new QVBoxLayout(this);
    lay->setContentsMargins(0,0,0,0);
    lay->addWidget(list_);
    connect(list_, &QListWidget::itemClicked, this, &PeerList::onItemClicked);
}

void PeerList::addOrUpdate(const lanc::Peer& p){
    QString key = QString::fromStdString(p.key);
    // 找已有项
    for(int i=0;i<list_->count();i++){
        QListWidgetItem* it = list_->item(i);
        if(it->data(Qt::UserRole).toString()==key){
            it->setIcon(QIcon(Avatar::make(QString::fromStdString(p.name), 36)));
            QString status = p.online ? "在线" : "离线";
            it->setText(QString::fromStdString(p.name) + "\n" + QString::fromStdString(p.ip) + "  ·  " + status);
            return;
        }
    }
    // 新建
    auto* it = new QListWidgetItem;
    it->setIcon(QIcon(Avatar::make(QString::fromStdString(p.name), 36)));
    QString status = p.online ? "在线" : "离线";
    it->setText(QString::fromStdString(p.name) + "\n" + QString::fromStdString(p.ip) + "  ·  " + status);
    it->setData(Qt::UserRole, key);
    it->setData(Qt::UserRole+1, QString::fromStdString(p.ip));
    list_->addItem(it);
    // 选中第一个 peer 时自动选中
    if(list_->count()==1) list_->setCurrentItem(it);
}

void PeerList::removePeer(const QString& key){
    for(int i=0;i<list_->count();i++){
        if(list_->item(i)->data(Qt::UserRole).toString()==key){
            delete list_->takeItem(i);
            return;
        }
    }
}

void PeerList::clear(){
    list_->clear();
    selectedKey_.clear();
}

int PeerList::onlineCount() const {
    int n=0;
    for(int i=0;i<list_->count();i++) n++;
    return n;
}

void PeerList::onItemClicked(){
    QListWidgetItem* it = list_->currentItem();
    if(it){
        selectedKey_ = it->data(Qt::UserRole).toString();
        emit peerSelected(selectedKey_);
    }
}

#include "PeerList.moc"