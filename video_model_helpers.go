package main

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/bootdotdev/learn-file-storage-s3-golang-starter/internal/database"
)

func (cfg *apiConfig) dbVideoToSignedVideo(video database.Video) (database.Video, error) {
	urlParams := video.VideoURL

	if urlParams == nil || *urlParams == "" {
		return video, nil
	}

	params := strings.Split(*urlParams, ",")
	if len(params) < 2 {
		return database.Video{}, fmt.Errorf(`Failed to get "bucket,key" url params from db, to get presigned vido url. Expected to have len(params) < 2, but got params: %s`, *urlParams)
	}

	videoUrl, err := generatePresignedURL(cfg.s3Client, params[0], params[1], time.Hour)
	if err != nil {
		return database.Video{}, fmt.Errorf(`Failed to generate presigned url for stored video. Err: %w`, err)
	}

	newVideo := video
	newVideo.VideoURL = &videoUrl

	return newVideo, nil
}

func generatePresignedURL(s3Client *s3.Client, bucket, key string, expireTime time.Duration) (string, error) {
	presignClient := s3.NewPresignClient(s3Client)
	params := s3.GetObjectInput{
		Bucket: &bucket,
		Key:    &key,
	}
	presignedReq, err := presignClient.PresignGetObject(context.Background(), &params, s3.WithPresignExpires(expireTime))
	if err != nil {
		return "", err
	}
	return presignedReq.URL, nil
}
