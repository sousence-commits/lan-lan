#pragma once
// ChatView.h — 右侧聊天区（QQ 风格气泡 + 输入框 + 发送文字/文件）
#include <QWidget>
#include <QString>

class QLineEdit;
class QPushButton;
class QScrollArea;
class QVBoxLayout;

class ChatView : public QWidget {
    Q_OBJECT
public:
    explicit ChatView(QWidget* parent=nullptr);
    void appendIncoming(const QString& peerName, const QString& text);
    void appendOutgoing(const QString& text);
    void appendSystem(const QString& text);
    void appendFileEvent(const QString& text);
    void setPeerTitle(const QString& title);
signals:
    void textSendRequested(const QString& text);
    void fileSendRequested();
private slots:
    void onSend();
private:
    void addBubble(const QString& html, bool incoming);
    void addSystem(const QString& text);
    QScrollArea* scroll_;
    QWidget* inner_;
    QVBoxLayout* layout_;
    QLineEdit* input_;
    QPushButton* sendBtn_;
    QPushButton* fileBtn_;
    QString peerTitle_;
};