package entity

type User struct {
	ID            uint64 `gorm:"primaryKey" json:"id"`
	Name          string `gorm:"size:200" json:"name"`
	Email         string `gorm:"size:255;not null" json:"email"`
	EmailVerified bool   `gorm:"not null;default:false" json:"email_verified"`
	Status        string `gorm:"size:24;not null;default:'ACTIVE'" json:"status"`
}

func (User) TableName() string {
	return "users"
}
