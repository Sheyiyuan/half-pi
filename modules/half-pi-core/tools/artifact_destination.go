package tools

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"path/filepath"

	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/security"
)

// WriteArtifactDestination 流式接收附件，验证标识、大小和摘要后在工作区内原子创建文件。
// 目标必须是新文件，父目录必须已存在且解析后位于工作区内。
func WriteArtifactDestination(ctx context.Context, workDir, path, artifactID string, maxBytes int64, download func(io.Writer) (executor.ArtifactPublication, error)) (executor.ArtifactPublication, error) {
	var result executor.ArtifactPublication
	if err := ctx.Err(); err != nil {
		return result, err
	}
	if !executor.ValidArtifactID(artifactID) || maxBytes <= 0 || download == nil {
		return result, errors.New("无效的附件写入请求")
	}
	workspace, relative, err := artifactDestinationPath(workDir, path)
	if err != nil {
		return result, err
	}
	dir, name := filepath.Dir(relative), filepath.Base(relative)
	parent, err := openArtifactParent(workspace, dir)
	if err != nil {
		return result, err
	}
	defer parent.Close()
	if _, err := parent.Lstat(name); !errors.Is(err, os.ErrNotExist) {
		if err != nil {
			return result, artifactSourceError("检查附件目标", err)
		}
		return result, errors.New("附件目标已存在，请使用新文件路径")
	}

	tempName := ".half-pi-fetch-" + rand.Text() + ".part"
	temp, err := parent.OpenFile(tempName, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return result, artifactSourceError("创建附件临时文件", err)
	}
	defer parent.Remove(tempName)
	defer temp.Close()
	digest := sha256.New()
	writer := &artifactDestinationWriter{ctx: ctx, dst: temp, digest: digest, remaining: maxBytes}
	publication, err := download(writer)
	if writer.err != nil {
		return result, writer.err
	}
	if err != nil {
		return result, err
	}
	if err := publication.Validate(); err != nil {
		return result, fmt.Errorf("校验附件元数据: %w", err)
	}
	if publication.ArtifactID != artifactID || publication.SizeBytes != maxBytes-writer.remaining || publication.SHA256 != hex.EncodeToString(digest.Sum(nil)) {
		return result, errors.New("附件标识、大小或 SHA-256 与传输数据不符")
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	if err := temp.Sync(); err != nil {
		return result, artifactSourceError("同步附件临时文件", err)
	}
	info, err := temp.Stat()
	if err != nil {
		return result, artifactSourceError("检查附件临时文件", err)
	}
	if err := temp.Close(); err != nil {
		return result, artifactSourceError("关闭附件临时文件", err)
	}
	currentWorkspace, currentRelative, err := artifactDestinationPath(workDir, path)
	if err != nil || currentWorkspace != workspace || currentRelative != relative {
		return result, errors.New("附件目标在下载期间发生变化")
	}
	if err := commitArtifactDestination(ctx, workspace, dir, parent, tempName, name, info, publication.SizeBytes); err != nil {
		return result, err
	}
	return publication, nil
}

func artifactDestinationPath(workDir, path string) (workspace, relative string, err error) {
	risk, reason := security.ClassifyArtifactDestination(path)
	if risk == security.RiskForbidden {
		return "", "", errors.New(reason)
	}
	workspace, err = filepath.Abs(workDir)
	if err != nil {
		return "", "", artifactSourceError("解析工作区", err)
	}
	realWorkspace, err := filepath.EvalSymlinks(workspace)
	if err != nil {
		return "", "", artifactSourceError("解析工作区", err)
	}
	if filepath.IsAbs(path) {
		var ok bool
		relative, ok = artifactRelativePath(workspace, path)
		if !ok {
			relative, ok = artifactRelativePath(realWorkspace, path)
			if !ok {
				return "", "", errors.New("附件目标必须位于工作区内")
			}
		}
	} else {
		if !filepath.IsLocal(path) || filepath.Clean(path) == "." {
			return "", "", errors.New("附件目标必须位于工作区内")
		}
		relative = filepath.Clean(path)
	}
	parent, err := filepath.EvalSymlinks(filepath.Join(realWorkspace, filepath.Dir(relative)))
	if err != nil {
		return "", "", artifactSourceError("解析附件目标父目录", err)
	}
	parentRelative, err := filepath.Rel(realWorkspace, parent)
	if err != nil || !filepath.IsLocal(parentRelative) {
		return "", "", errors.New("附件目标父目录必须位于工作区内")
	}
	name := filepath.Base(relative)
	realRisk, reason := security.ClassifyArtifactDestination(filepath.Join(parent, name))
	if realRisk == security.RiskForbidden {
		return "", "", errors.New(reason)
	}
	if realRisk == security.RiskSensitive && risk == security.RiskSafe {
		return "", "", errors.New("请使用附件目标的实际路径申请审批")
	}
	return realWorkspace, filepath.Join(parentRelative, name), nil
}

func commitArtifactDestination(ctx context.Context, workspace, dir string, parent *os.Root, tempName, name string, info os.FileInfo, size int64) error {
	// 下载期间父目录可能被替换或移走，提交前重新从工作区根核对。
	current, err := openArtifactParent(workspace, dir)
	if err != nil {
		return err
	}
	defer current.Close()
	before, err := parent.Stat(".")
	if err != nil {
		return artifactSourceError("检查附件父目录", err)
	}
	after, err := current.Stat(".")
	if err != nil || !os.SameFile(before, after) {
		return errors.New("附件父目录在下载期间发生变化")
	}
	staged, err := current.Lstat(tempName)
	if err != nil || !os.SameFile(info, staged) || staged.Size() != size || !info.ModTime().Equal(staged.ModTime()) {
		return errors.New("附件临时文件在提交前发生变化")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// 与 write_file 创建文件时一致，原子链接可避免 rename 覆写并发出现的文件。
	if err := current.Link(tempName, name); err != nil {
		if errors.Is(err, os.ErrExist) {
			return errors.New("附件目标已存在，请使用新文件路径")
		}
		return artifactSourceError("原子创建附件", err)
	}
	return nil
}

type artifactDestinationWriter struct {
	ctx       context.Context
	dst       io.Writer
	digest    hash.Hash
	remaining int64
	err       error
}

func (w *artifactDestinationWriter) Write(data []byte) (int, error) {
	if w.err != nil {
		return 0, w.err
	}
	if w.err = w.ctx.Err(); w.err != nil {
		return 0, w.err
	}
	if int64(len(data)) > w.remaining {
		w.err = errors.New("附件超过下载字节上限")
		return 0, w.err
	}
	count, err := w.dst.Write(data)
	if err != nil {
		w.err = artifactSourceError("写入附件临时文件", err)
		return count, w.err
	}
	if count != len(data) {
		w.err = io.ErrShortWrite
		return count, w.err
	}
	w.digest.Write(data)
	w.remaining -= int64(count)
	return count, nil
}
